package server

import (
	"path"
	"strings"

	"aide/internal/shellcmd"
)

// Recognize only the literal default-directory invocation. The output path is
// a metadata candidate; Next configuration can override it.
func terminalBenchNextBuild(command string) bool {
	commands, joins, ok := shellcmd.LiteralCommands(command)
	if !ok || len(commands) != 1 || len(joins) != 0 {
		return false
	}
	words := terminalBenchEvidenceCommandWords(commands[0])
	if len(words) == 3 {
		switch words[0] {
		case "node", "/usr/local/bin/node", "/usr/bin/node", "/bin/node":
		default:
			return false
		}
		words = words[1:]
	}
	if len(words) != 2 || words[1] != "build" {
		return false
	}
	switch words[0] {
	case "/app/node_modules/next/dist/bin/next", "node_modules/next/dist/bin/next", "./node_modules/next/dist/bin/next":
		return true
	}
	return false
}

// Prioritize only previously observed project files. Their live receipts must
// still be revalidated before their bodies enter the review.
func terminalBenchNextBuildFilePriority(p string) (int, bool) {
	switch p {
	case "/app/node_modules/next/dist/bin/next":
		return -20, true
	case "/app/next.config.js", "/app/next.config.mjs", "/app/next.config.cjs", "/app/next.config.ts":
		return -10, true
	case "/app/package.json", "/app/tsconfig.json":
		return -9, true
	}
	if !strings.HasPrefix(p, "/app/") || strings.Contains(p, "/node_modules/") {
		return 0, false
	}
	ext := strings.ToLower(path.Ext(p))
	switch ext {
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs":
	default:
		return 0, false
	}
	if strings.HasPrefix(p, "/app/app/") || strings.HasPrefix(p, "/app/src/app/") ||
		strings.HasPrefix(p, "/app/pages/") || strings.HasPrefix(p, "/app/src/pages/") {
		return -8, true
	}
	if strings.HasPrefix(p, "/app/lib/") || strings.HasPrefix(p, "/app/components/") ||
		strings.HasPrefix(p, "/app/src/lib/") || strings.HasPrefix(p, "/app/src/components/") {
		return -7, true
	}
	return 0, false
}
