package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A selected pp365 file is staged locally, keeping remote credentials in the host.
func (a *App) stagePP365Document(ctx context.Context, src Source, name string) (string, string, string, int64, error) {
	c, token, err := a.pp365Source(ctx, src, name, false)
	if err != nil {
		return "", "", "", 0, err
	}
	res, err := c.do(ctx, http.MethodGet, "/v1/documents/"+c.doc+"/download", token, nil, "")
	if err != nil {
		return "", "", "", 0, err
	}
	defer res.Body.Close()
	rev := res.Header.Get("X-PP365-Revision")
	if !pp365ID.MatchString(rev) || res.Header.Get("ETag") != `"`+rev+`"` {
		return "", "", "", 0, errPP365Conflict
	}
	dir := filepath.Join(a.dataPath, "plugin-document-staging")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", "", "", 0, err
	}
	f, err := os.CreateTemp(dir, "remote-")
	if err != nil {
		return "", "", "", 0, err
	}
	nameOnDisk := f.Name()
	ok := false
	defer func() {
		f.Close()
		if !ok {
			os.Remove(nameOnDisk)
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), res.Body)
	if err != nil || res.ContentLength >= 0 && n != res.ContentLength {
		return "", "", "", 0, errors.New("pp365 文件读取中断")
	}
	if err = f.Sync(); err != nil {
		return "", "", "", 0, err
	}
	ok = true
	return nameOnDisk, hex.EncodeToString(h.Sum(nil)), c.binding + "." + rev, n, nil
}

func (a *App) commitPP365Document(ctx context.Context, s pluginDocumentSelection, stage *pluginDocumentStage, d *pluginDocumentBinding, admit func() error) (string, error) {
	if stage.Version != d.SnapshotVersion || !pp365ID.MatchString(d.RemoteRevision) {
		return "", errPP365Conflict
	}
	a.mu.Lock()
	src, ok := a.findSource(s.Source)
	a.mu.Unlock()
	if !ok {
		return "", errPP365Auth
	}
	c, token, err := a.pp365Source(ctx, src, s.Path, true)
	if err != nil {
		return "", err
	}
	f, err := os.Open(stage.Path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	digest, err := pluginDocumentDigest(ctx, f)
	if err != nil {
		return "", err
	}
	if stage.ExpectedSHA256 != "" && (stage.ExpectedSHA256 != digest || d.RemoteReferenceVersion != c.binding+"."+d.RemoteRevision) {
		return "", errPP365Conflict
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	if err = admit(); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.origin+"/v1/documents/"+c.doc+"/stream", f)
	if err != nil {
		return "", err
	}
	req.ContentLength = stage.Size
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/vnd.professional-project.stream+json")
	req.Header.Set("If-Match", `"`+d.RemoteRevision+`"`)
	req.Header.Set("X-Content-SHA256", digest)
	transport, ok := c.http.Transport.(*http.Transport)
	if !ok {
		return "", errors.New("pp365 传输配置不可用")
	}
	streamTransport := transport.Clone()
	streamTransport.ResponseHeaderTimeout = 0
	// Let older servers, stale revisions and revoked grants reject the request
	// before sending a potentially multi-gigabyte body.
	req.Header.Set("Expect", "100-continue")
	streamTransport.ExpectContinueTimeout = 2 * time.Second
	defer streamTransport.CloseIdleConnections()
	streamClient := *c.http
	streamClient.Transport = streamTransport
	streamClient.Timeout = 0 // cancellation and deadline come from the save operation
	res, err := streamClient.Do(req)
	if err != nil {
		return "", errors.New("pp365 保存结果未确认，请重新打开核对版本")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", pp365StreamError(res)
	}
	var revision struct {
		ID string `json:"id"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&revision) != nil || !pp365ID.MatchString(revision.ID) || strings.Trim(res.Header.Get("ETag"), `"`) != revision.ID {
		return "", errors.New("pp365 保存结果未确认，请重新打开核对版本")
	}
	a.mu.Lock()
	old := d.Snapshot
	d.Snapshot = stage.Path
	d.SnapshotVersion = digest
	d.RemoteRevision = revision.ID
	d.RemoteReferenceVersion = c.binding + "." + revision.ID
	d.Stage = nil
	a.mu.Unlock()
	if old != stage.Path {
		_ = os.Remove(old)
	}
	return digest, nil
}

// Never forward an arbitrary upstream response (which may contain credentials,
// proxy HTML or document contents) to the workbench or model.
func pp365StreamError(res *http.Response) error {
	detail := "服务端未确认写入，请重新打开项目核对版本"
	switch res.StatusCode {
	case http.StatusConflict, http.StatusPreconditionFailed:
		return errPP365Conflict
	case http.StatusUnauthorized:
		return errPP365Auth
	case http.StatusForbidden:
		detail = "引用没有写入权限，或项目已归档"
	case http.StatusMethodNotAllowed, http.StatusNotImplemented:
		detail = "服务端不支持流式保存，请将 pp365 升级至 0.1.2 或更高版本"
	case http.StatusNotFound:
		detail = "找不到文件或流式保存接口，请检查引用及 pp365 服务端版本"
	case http.StatusRequestEntityTooLarge:
		detail = "上传被拒绝，请检查网关和服务端的请求大小限制"
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		detail = "服务繁忙，请稍后再试"
	case http.StatusBadRequest, http.StatusInternalServerError:
		var problem struct {
			Code string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&problem)
		switch problem.Code {
		case "invalid_manifest":
			detail = "请求缺少有效版本、文件长度或摘要"
		case "digest_mismatch":
			detail = "传输中断或文件长度、摘要不一致"
		case "save_failed":
			detail = "服务端未能校验或保存 PP 文件"
		case "storage_error":
			detail = "服务端暂存失败，请检查可用空间及写入权限"
		}
	}
	return fmt.Errorf("pp365 保存失败（HTTP %d），%s", res.StatusCode, detail)
}
