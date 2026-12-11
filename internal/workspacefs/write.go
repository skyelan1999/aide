package workspacefs

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path"
)

// 版本冲突文案与既有实现逐字一致：它们直接作为 HTTP 409 的 body 透出。
var (
	ErrFileDeleted = errors.New("文件已被删除，请重新打开")
	ErrFileChanged = errors.New("文件已改变或已存在，请重新打开后再保存")
)

// Hash 是编辑器的版本指纹（sha256 十六进制）。
// 读、写、冲突检测必须用同一个实现，否则保存会被误判为并发修改。
func Hash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// CheckVersion 读取当前内容并与客户端持有的指纹比对，用于保存前的乐观锁。
//   - 文件不存在：expected 为空视为“新建”，放行；否则说明已被删除；
//   - 读取失败：原样返回（含二进制、越界、权限等）；
//   - 指纹不一致：ErrFileChanged。
func CheckVersion(root *os.Root, p, expected string) error {
	b, err := ReadText(root, p)
	return CheckReadVersion(b, err, expected)
}

// CheckReadVersion 是 CheckVersion 对“已读到的内容 + 读取错误”的形式，
// 供已经做过一次读取的调用方复用，避免重复 IO。
func CheckReadVersion(b []byte, err error, expected string) error {
	if errors.Is(err, os.ErrNotExist) {
		if expected == "" {
			return nil
		}
		return ErrFileDeleted
	}
	if err != nil {
		return err
	}
	if Hash(b) != expected {
		return ErrFileChanged
	}
	return nil
}

// WriteText 把文本写到根内的相对路径：先校验路径策略，再补齐父目录，
// 最后按“保留既有权限、原子替换”的方式落盘。
func WriteText(root *os.Root, p string, b []byte) error {
	if err := CleanRel(p); err != nil {
		return err
	}
	if err := root.MkdirAll(path.Dir(p), 0755); err != nil {
		return err
	}
	mode := os.FileMode(0644)
	if st, err := root.Stat(p); err == nil {
		mode = st.Mode().Perm()
	}
	return WriteAtomic(root, p, b, mode)
}

// WriteAtomic 在目标同目录写临时文件、fsync 后 rename 覆盖，避免读到半截文件。
// 临时文件前缀与既有实现一致（.aide-write-），失败路径一律清理。
func WriteAtomic(root *os.Root, p string, b []byte, mode os.FileMode) error {
	tmp := path.Join(path.Dir(p), ".aide-write-"+randomID())
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return root.Rename(tmp, p)
}

func randomID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
