package server

import (
	"path"
	"regexp"
	"strings"
)

// Recognize a complete boundary clause, not just the prefix of a prohibition
// such as "不要修改其他文件和本文件". This also covers narrower wording like
// "别改其他文件" without making every occurrence of "改" a global veto.
var otherFilesRestriction = regexp.MustCompile(`(?i)(?:^|[，,。.;；])\s*(?:` +
	`请?(?:不要|不准|不可|不允许|禁止|别|不得|不能|勿)再?(?:修改|改动|更改|编辑|改|写入)\s*(?:其他|其它|其余)的?文件` +
	`|(?:do not|don't|never)\s+(?:edit|change|modify|write(?: to)?)\s+(?:any |the )?other files?)\s*(?:$|[，,。.;；])`)

var directFileAction = regexp.MustCompile(`(?i)^(?:(?:请|请帮我|帮我)?\s*(?:(?:使用|用|通过|调用)\s*write_file\s*)?` +
	`(?:在(?:当前)?(?:工作区|工作空间|工作目录)(?:下|里|中)?)?\s*(?:只|仅)?(新建|创建|新增|修改|编辑|更新|写入)\s*(?:文件\s+)?` +
	`|(?:please )?(?:only )?(create|update|edit|modify|write)\s+(?:file\s+)?)`)

var scopedFileConflict = regexp.MustCompile(`(?i)撤销|取消|停止|改为|改成|只预览|只读|(?:不准|禁止|不要|别|勿)(?:新建|创建|改|写)|\b(?:cancel|instead|stop|do not|don't|never)\b`)

// Only the local veto examines the request without its scope clause.
// The independent reviewer still receives every word of the original prompt.
func fileIntentRestricted(t *Task, prompt string) bool {
	loc := otherFilesRestriction.FindStringIndex(prompt)
	if loc == nil {
		return approvalNoWrite.MatchString(prompt)
	}
	if len(t.Files) != 1 || prompt != t.Prompt || strings.ContainsAny(prompt, "\r\n") {
		return true
	}
	remainder := prompt[:loc[0]] + " " + prompt[loc[1]:]
	return approvalNoWrite.MatchString(remainder) || scopedFileConflict.MatchString(remainder) ||
		!directWorkspaceFile(strings.TrimSpace(prompt), t.Files[0])
}

// Require a literal, exact workspace-relative target. Being mentioned as
// context or sharing a basename does not put a file inside the boundary.
func directWorkspaceFile(prompt string, f Change) bool {
	if f.Source != "" || f.Binding != "" || f.TargetPath != "" || f.Applied || safePath(f.Path) != nil || path.Clean(f.Path) != f.Path || f.Path == "." {
		return false
	}
	action := directFileAction.FindStringSubmatch(prompt)
	if action == nil {
		return false
	}
	switch strings.ToLower(action[1] + action[2]) {
	case "新建", "创建", "新增", "create":
		if f.Before != "" || f.BaseHash != "" {
			return false
		}
	}
	target, _, _ := strings.Cut(prompt[len(action[0]):], ". ")
	if i := strings.IndexAny(target, "，,；;。"); i >= 0 {
		target = target[:i]
	}
	target = strings.TrimSpace(target)
	return target == f.Path || target == "`"+f.Path+"`" || target == "\""+f.Path+"\""
}
