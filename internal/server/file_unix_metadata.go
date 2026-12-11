package server

import (
	"os"
	"regexp"

	"aide/internal/workspacefs"
)

// fileUnixMetadata 是本地与远端共用的线上形状（JSON 字段名即前端契约）。
// 本地目录项的 POSIX 元数据由 internal/workspacefs 采集后转换成本类型，
// 远端则由 parseSFTPList 解析 ls -l 文本填充。
type fileUnixMetadata struct {
	Owner       string `json:"owner"`
	Group       string `json:"group"`
	Permissions string `json:"permissions"`
	UID         string `json:"uid,omitempty"`
	GID         string `json:"gid,omitempty"`
}

func fileUnixPermissions(mode os.FileMode) string { return workspacefs.Permissions(mode) }

var reportedUnixPermissions = regexp.MustCompile(`^[dl-][r-][w-][xsS-][r-][w-][xsS-][r-][w-][xtT-][+@.]?$`)

func reportedFileUnixMetadata(mode, owner, group string) *fileUnixMetadata {
	if !reportedUnixPermissions.MatchString(mode) || owner == "" || group == "" {
		return nil
	}
	return &fileUnixMetadata{Owner: owner, Group: group, Permissions: mode}
}
