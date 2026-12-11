package server

// ── 附件扩展（#63 扩展：可解析文档 + 图片多模态）─────────────────────────────
//
// 原 attachmentContext 只接受 UTF-8 文本，docx/pdf/xlsx/pptx 一律报"不支持二进制文件"。
// 本扩展：
//   1. 可解析文档（docx/pdf/xlsx/pptx）由后端调 scripts/office/extract_text.py 提取文本，
//      注入 <untrusted-file> 文本上下文——不依赖模型视觉能力，任何模型都能读。
//   2. 图片（png/jpg/jpeg/gif/webp）按多模态 image_url 附加，不在本地读取阶段设置固定文件大小上限。
//   3. 大文件截断标注；提取失败明确报错；无法解析的二进制改为路径引用（交由文件工具读取），不阻断整轮任务。
//
// 后端只提供提取与发送能力；附件 chip 的保留/删除由前端处理。

import (
	"aide/internal/modelcaps"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
)

const (
	// maxDocExtractChars 单个文档提取文本上限（按 rune 计），超出截断并标注。
	maxDocExtractChars = 60000
	// maxAttachmentTextBytes bounds extraction/assembly memory independently of the
	// selected model's token window. It is not an upload or model-context limit.
	maxAttachmentTextBytes = 16 << 20
)

// documentAttachmentExts 可由后端提取文本的文档扩展名 → 展示名。
var documentAttachmentExts = map[string]string{
	".docx": "Word",
	".pdf":  "PDF",
	".xlsx": "Excel",
	".pptx": "PowerPoint",
}

// imageAttachmentTypes 图片扩展名 → MIME 类型。
var imageAttachmentTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
}

var errUnsupportedImageAttachment = errors.New("图片内容不是可内联的 PNG、JPEG、GIF 或 WebP")

// Small local media attachments are explicitly selected by the user. The
// selected-model gate runs before any provider request; arbitrary binary files
// never become media input by guessing their contents.
var qwenMediaAttachmentTypes = map[string]string{
	".wav": "audio/wav", ".mp3": "audio/mpeg", ".mp4": "video/mp4",
}

// MessageImage 是随 outgoing 用户消息附带的一张图片（多模态）。
// json:"-" 不持久化、不进 UI 历史：图片是工作区文件，每次 run 重新附加。
type MessageImage struct {
	MediaType string
	DataURL   string
	Format    string
}

// ── 视觉能力检测 ──────────────────────────────────────────────────────────────

// knownVisionFragments 模型未显式声明 vision 时，按模型 id 小写子串粗判支持视觉。
// 仅放高置信片段，避免把普通文本模型误判为视觉模型。
var knownVisionFragments = []string{
	"gpt-4o", "gpt-4.1", "gpt-4-turbo", "gpt-5",
	"claude-3", "claude-4",
	"gemini",
	"qwen-vl", "qvq", "-vl", "_vl",
	"glm-4v", "glm-4.5v", "glm-4.6v",
	"deepseek-vl",
	"step-1v", "step-2v",
	"vision",
}

// modelSupportsVision 判断模型是否支持图片输入：先看用户在模型列表里的显式声明，
// 再按已知视觉模型清单兜底。纯函数，不持锁。
func modelSupportsVision(modelID string, models []ModelRef) bool {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return false
	}
	for _, m := range models {
		if m.ID == modelID {
			if status := m.Capabilities["vision"]; status == "supported" {
				return true
			} else if status == "unsupported" {
				return false
			}
			if m.Vision {
				return true
			}
		}
	}
	if modelcaps.QwenModernVision(modelID) {
		return true
	}
	low := strings.ToLower(modelID)
	for _, frag := range knownVisionFragments {
		if strings.Contains(low, frag) {
			return true
		}
	}
	return false
}

// recommendedVisionModels 不支持视觉时给前端/用户的推荐清单。
func recommendedVisionModels() []string {
	return []string{"gpt-4o", "gpt-4.1", "qwen-vl-max", "qwen-vl-plus", "glm-4v", "deepseek-vl", "gemini-2.0-flash", "claude-3.5-sonnet"}
}

// visionGateLocked 保留旧调用接口；图片始终透传，音频/视频仍按格式与模型要求校验。调用方必须持有 a.mu。
func (a *App) visionGateLocked(images []MessageImage) error {
	return visionGateForConfig(a.settings, images)
}

// ── 提取与读取 ────────────────────────────────────────────────────────────────

// extractDocumentText 调 scripts/office/extract_text.py 提取 docx/pdf/xlsx/pptx 文本。
// 远端工作区/引用先按绑定来源取得有界快照；脚本只解析临时字节。
func (a *App) extractDocumentText(att Attachment) (string, error) {
	if err := safePath(att.Path); err != nil {
		return "", err
	}
	if att.Root == "source" || a.workspaceMode() == "ssh" {
		raw, err := a.attachmentSourceBytes(att)
		if err != nil {
			return "", err
		}
		return officeExtractTextLimit(raw, strings.ToLower(path.Ext(att.Path)), officeMaxStdout)
	}
	root, err := a.root(att.Root)
	if err != nil {
		return "", err
	}
	st, err := root.Stat(att.Path)
	if err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("文件不存在或不是普通文件: %s", att.Path)
	}
	raw, err := readRawBytes(root, att.Path)
	if err != nil {
		return "", err
	}
	// Keep the attachment caller's existing rune budget; the common parser
	// still bounds raw input, expansion, address space and generated output.
	return officeExtractTextLimit(raw, strings.ToLower(path.Ext(att.Path)), officeMaxStdout)
}

// readLocalImage 读取本地工作区图片原始字节并编码为 data URL。
func (a *App) readLocalImage(att Attachment) (MessageImage, error) {
	return a.readLocalMedia(att, imageAttachmentTypes[strings.ToLower(path.Ext(att.Path))])
}

func messageImageFromBytes(att Attachment, b []byte, mediaType string) (MessageImage, error) {
	if mediaType == "" {
		return MessageImage{}, errors.New("不支持的媒体格式")
	}
	format := strings.TrimPrefix(strings.ToLower(path.Ext(att.Path)), ".")
	if strings.HasPrefix(mediaType, "image/") {
		detected := http.DetectContentType(b)
		supported := false
		for _, allowed := range imageAttachmentTypes {
			if detected == allowed {
				supported = true
				break
			}
		}
		if !supported {
			return MessageImage{}, fmt.Errorf("%w（检测为 %s）", errUnsupportedImageAttachment, detected)
		}
		// A clipboard filename is only a label. Use the actual bytes so a JPEG or
		// TIFF named .png is never sent to a provider with a false PNG MIME type.
		mediaType = detected
		format = strings.TrimPrefix(detected, "image/")
	}
	return MessageImage{
		MediaType: mediaType,
		DataURL:   "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(b),
		Format:    format,
	}, nil
}

func (a *App) readLocalMedia(att Attachment, mediaType string) (MessageImage, error) {
	if mediaType == "" {
		return MessageImage{}, errors.New("不支持的媒体格式")
	}
	if a.workspaceMode() == "ssh" || att.Root == "source" {
		b, err := a.attachmentSourceBytes(att)
		if err != nil {
			return MessageImage{}, err
		}
		return messageImageFromBytes(att, b, mediaType)
	}
	if err := safePath(att.Path); err != nil {
		return MessageImage{}, err
	}
	root, err := a.root(att.Root)
	if err != nil {
		return MessageImage{}, err
	}
	f, err := root.Open(att.Path)
	if err != nil {
		return MessageImage{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return MessageImage{}, err
	}
	if !info.Mode().IsRegular() {
		return MessageImage{}, errors.New("只支持普通图片文件")
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return MessageImage{}, err
	}
	return messageImageFromBytes(att, b, mediaType)
}

// truncateExtract 按 rune 截断超长提取文本，并标注"已截断/共 N 字"。
func truncateExtract(text string) string {
	r := []rune(text)
	if len(r) <= maxDocExtractChars {
		return text
	}
	return string(r[:maxDocExtractChars]) +
		fmt.Sprintf("\n[…文档过长已截断，共 %d 字，仅展示前 %d 字]", len(r), maxDocExtractChars)
}

// friendlyAttachError 把"不支持二进制文件"等拒绝改写成可操作文案；其余错误原样返回。
func isBinaryAttachmentError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "不支持二进制文件")
}

func friendlyAttachError(path string, err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if strings.Contains(msg, "不支持二进制文件") || strings.Contains(msg, "只支持普通文本文件") {
		return fmt.Errorf("文件 %s 为 aide 暂不能内联解析的二进制格式；请保留路径引用，让 aide 用文件工具读取，或另存为文本后附加", path)
	}
	return err
}

// outgoingMessages 把内部 []Message 转成发给 Chat Completions 的消息数组。
// 携带 Images 的用户消息把 content 从字符串改为多模态 parts 数组；其余消息原样透传。
func outgoingMessages(msgs []Message) []any {
	out := make([]any, len(msgs))
	for i := range msgs {
		m := &msgs[i]
		if len(m.Images) == 0 {
			copy := *m
			copy.DeepSeekReasoning = nil
			copy.ResponseItems = nil
			copy.ResponseModel = ""
			if copy.Type == "tool_visual_evidence" {
				copy.Type = ""
				copy.Content += "\n[Image payload absent in this request. Regenerate before making further visual claims.]"
			}
			copy.ContextOpaqueReason = ""
			copy.SourceRunID = ""
			copy.CreatedAt = ""
			out[i] = copy
			continue
		}
		parts := []any{map[string]any{"type": "text", "text": m.Content}}
		for _, img := range m.Images {
			if strings.HasPrefix(img.MediaType, "audio/") {
				parts = append(parts, map[string]any{"type": "input_audio", "input_audio": map[string]any{"data": img.DataURL, "format": img.Format}})
				continue
			}
			if strings.HasPrefix(img.MediaType, "video/") {
				parts = append(parts, map[string]any{"type": "video_url", "video_url": map[string]any{"url": img.DataURL}})
				continue
			}
			parts = append(parts, map[string]any{
				"type":      "image_url",
				"image_url": map[string]any{"url": img.DataURL},
			})
		}
		mm := map[string]any{"role": m.Role, "content": parts}
		if m.ToolCallID != "" {
			mm["tool_call_id"] = m.ToolCallID
		}
		out[i] = mm
	}
	return out
}

// directoryAttachmentContext attaches a bounded direct listing, not recursive file contents.
func (a *App) directoryAttachmentContext(att Attachment) (string, error) {
	if err := validTransferPath(att.Path); err != nil {
		return "", err
	}
	var items []map[string]any
	var err error
	switch att.Root {
	case "source":
		if att.Source == "" {
			return "", errors.New("缺少引用来源 ID")
		}
		loc, e := a.transferLocation(att.Source, false)
		if e != nil {
			return "", e
		}
		items, err = a.transferChildren(loc, att.Path)
	case "", "workspace":
		items, err = a.listWorkspaceDir(att.Path)
	case "context":
		r, e := a.root(att.Root)
		if e != nil {
			return "", e
		}
		items, err = a.listLocalDir(r, att.Path)
	default:
		return "", errors.New("不支持的附件来源")
	}
	if err != nil {
		return "", fmt.Errorf("读取目录附件 %s: %w", att.Path, err)
	}
	body := fmt.Sprintf("[目录附件；来源=%s；仅列出直接子项，不包含文件正文。需要正文时按来源与路径使用读取工具。]\n", att.Source)
	for i, item := range items {
		if i >= 200 || len(body) >= 20000 {
			body += "[目录清单已截断]\n"
			break
		}
		kind := "文件"
		if item["dir"] == true {
			kind = "目录"
		}
		body += fmt.Sprintf("%s %q\n", kind, item["name"])
	}
	if len(items) == 0 {
		body += "[空目录]\n"
	}
	return body, nil
}
