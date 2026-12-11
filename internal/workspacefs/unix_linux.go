//go:build linux

package workspacefs

import (
	"os"
	"os/user"
	"strconv"
	"syscall"
)

// newUnixReader 每个目录响应只解析一次账号名，而不是每个文件解析一次；
// 运行时缺少账号库时退化为数字 ID。
func newUnixReader() func(os.DirEntry) *UnixMetadata {
	owners, groups := map[uint32]string{}, map[uint32]string{}
	return func(entry os.DirEntry) *UnixMetadata {
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return nil
		}
		uid, gid := strconv.FormatUint(uint64(stat.Uid), 10), strconv.FormatUint(uint64(stat.Gid), 10)
		owner, ok := owners[stat.Uid]
		if !ok {
			owner = uid
			if account, err := user.LookupId(uid); err == nil && account.Username != "" {
				owner = account.Username
			}
			owners[stat.Uid] = owner
		}
		group, ok := groups[stat.Gid]
		if !ok {
			group = gid
			if account, err := user.LookupGroupId(gid); err == nil && account.Name != "" {
				group = account.Name
			}
			groups[stat.Gid] = group
		}
		return &UnixMetadata{Owner: owner, Group: group, Permissions: Permissions(info.Mode()), UID: uid, GID: gid}
	}
}
