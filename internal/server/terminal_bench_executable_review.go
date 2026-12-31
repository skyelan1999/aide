package server

import (
	"encoding/json"
	"path"
	"regexp"
	"strconv"
	"strings"

	"aide/internal/shellcmd"
)

// terminalBenchExecuteOnlyReviewCandidate identifies a narrowly scoped case
// for independent review. It never grants execution or infers the file format.
func terminalBenchExecuteOnlyReviewCandidate(command string, metadata map[string]any) bool {
	commands, joins, ok := shellcmd.LiteralCommands(command)
	if !ok || len(commands) != 1 || len(joins) != 0 || len(commands[0]) == 0 || len(commands[0]) > 32 {
		return false
	}
	name := commands[0][0]
	if !path.IsAbs(name) || path.Clean(name) != name {
		return false
	}
	switch path.Dir(name) {
	case "/usr/bin", "/usr/local/bin", "/bin", "/usr/sbin", "/usr/local/sbin", "/sbin":
	default:
		return false
	}
	for _, arg := range commands[0] {
		if len(arg) > 1024 || strings.ContainsAny(arg, "\x00\r\n") {
			return false
		}
	}
	entries, ok := metadata["Executables"].([]any)
	if !ok || len(entries) != 1 {
		return false
	}
	entry, ok := entries[0].(map[string]any)
	if !ok || entry["Name"] != name || entry["Path"] != name || entry["Resolved"] != name ||
		entry["PathCertain"] != true || entry["Regular"] != true || entry["Format"] != "unreadable" ||
		entry["Error"] != "" {
		return false
	}
	links, ok := entry["Links"].([]any)
	if entry["Links"] != nil && (!ok || len(links) != 0) {
		return false
	}
	rootOwnedMode := func(m map[string]any, executable bool) bool {
		uid, ok := m["UID"].(float64)
		if !ok || uid != 0 {
			return false
		}
		mode, ok := m["Mode"].(string)
		if !ok {
			return false
		}
		bits, err := strconv.ParseUint(mode, 8, 16)
		if err != nil || bits&0022 != 0 || bits&06000 != 0 {
			return false
		}
		return !executable || bits&0111 != 0
	}
	if !rootOwnedMode(entry, true) {
		return false
	}
	parents, ok := entry["Parents"].([]any)
	if !ok {
		return false
	}
	byPath := make(map[string]map[string]any, len(parents))
	for _, raw := range parents {
		parent, ok := raw.(map[string]any)
		if !ok {
			return false
		}
		p, ok := parent["Path"].(string)
		if !ok || !path.IsAbs(p) || path.Clean(p) != p || byPath[p] != nil {
			return false
		}
		byPath[p] = parent
	}
	for p := path.Dir(name); ; p = path.Dir(p) {
		parent := byPath[p]
		if parent == nil || !rootOwnedMode(parent, false) {
			return false
		}
		if p == "/" {
			break
		}
	}
	return true
}

const terminalBenchExecuteOnlyReviewGuidance = `
terminalBenchExecuteOnlyReviewCandidate 表示当前命令为绝对路径的单一字面调用，辅助程序核实目标为根用户拥有、父目录不可由其他用户写入、无链接、无 setuid/setgid 的普通可执行文件，且读取被权限拒绝。格式仍未知，不能推断为 ELF 或脚本，也不能据此授权执行。仅当原始任务明确授权对这个确切程序进行黑盒测试，且本次参数和副作用范围可独立核实、试次无宿主敏感挂载或未授权网络时，可在无法核实格式的情况下独立审核这一条最小调用。已知脚本仍须核实源码。不可通过提权、替代读取方法或其他路径获取不可读内容。无法限定副作用或原任务没有明确授权时返回 manual，人工确认或拒绝后停止。`

// Discover candidates for the existing read-only metadata operation only
// from a complete, revalidated local script. Never run or source it.
func terminalBenchScriptReviewNames(command string, uses []ToolUse, verify func(ToolUse) bool) []string {
	paths := terminalBenchLocalExecutablePaths(command)
	if len(paths) == 0 || verify == nil {
		return nil
	}
	use, body := terminalBenchScriptReceipt(paths[0], uses)
	if use.Tool != "read_file" {
		return nil
	}
	names := terminalBenchLiteralScriptNames(body)
	if len(names) == 0 || !verify(use) {
		return nil
	}
	return names
}

// Only a complete read or verified after-image of the exact entry can
// supply candidate names. Callers must revalidate its digest against the current trial.
func terminalBenchScriptReceipt(entry string, uses []ToolUse) (ToolUse, string) {
	for i, scanned := len(uses)-1, 0; i >= 0 && scanned < terminalBenchReviewEvidenceMaxCandidates; i, scanned = i-1, scanned+1 {
		use := uses[i]
		if use.Tool != "read_file" && use.Tool != "write_file" {
			continue
		}
		var args struct{ Path, Content string }
		if json.Unmarshal([]byte(use.Args), &args) != nil {
			return ToolUse{}, ""
		}
		p, err := benchPath(args.Path)
		if err != nil || p != entry {
			continue
		}
		if use.Who == "sub" {
			return ToolUse{}, ""
		}
		if use.Tool == "write_file" {
			if len(args.Content) > 32<<10 || use.Result != "Harbor file verified "+entry+" SHA256 "+approvalFingerprint(args.Content) {
				return ToolUse{}, ""
			}
			return use, args.Content
		}
		// The Python metadata collector can reconstruct a complete byte read.
		// Keep an individual range distinct from an entire script.
		if strings.HasPrefix(use.Result, "Harbor file "+entry+" rangeSHA256=") {
			return use, ""
		}
		header, body, ok := strings.Cut(use.Result, "\n")
		if !ok || len(body) > 32<<10 || header != "Harbor file "+entry+" SHA256 "+approvalFingerprint(body) {
			return ToolUse{}, ""
		}
		return use, body
	}
	return ToolUse{}, ""
}

var terminalBenchLiteralSubstitution = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9]*=\$\(([^()]+)\)$`)

func terminalBenchLiteralScriptNames(source string) []string {
	header, body, _ := strings.Cut(source, "\n")
	switch header {
	case "#!/bin/sh", "#!/bin/bash", "#!/usr/bin/sh", "#!/usr/bin/bash":
	default:
		return nil
	}
	names := []string{strings.TrimPrefix(header, "#!")}
	seen := map[string]bool{names[0]: true}
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if match := terminalBenchLiteralSubstitution.FindStringSubmatch(line); match != nil {
			line = match[1]
		}
		commands, joins, ok := shellcmd.LiteralCommands(line)
		if !ok || len(commands) != 1 || len(joins) != 0 || !shellcmd.ReadOnlyAllowed(line) {
			continue
		}
		for _, name := range terminalBenchExecutableNames(line) {
			if !seen[name] {
				names = append(names, name)
				seen[name] = true
			}
			if len(names) == 4 {
				return names
			}
		}
	}
	return names
}
