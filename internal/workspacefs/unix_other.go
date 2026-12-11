//go:build !linux

package workspacefs

import "os"

// newUnixReader 不在非 Linux 平台合成归属信息：其它系统的元数据不可直接映射为
// POSIX 的 owner/group/permissions。
func newUnixReader() func(os.DirEntry) *UnixMetadata {
	return func(os.DirEntry) *UnixMetadata { return nil }
}
