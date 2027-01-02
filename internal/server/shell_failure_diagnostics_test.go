package server

import (
	"errors"
	"strings"
	"testing"
)

// #968: filenames in validation code are data, not evidence that conversion ran.
func TestShellFailureDWGMetadataUsesActualError(t *testing.T) {
	command := `python3 -c 'source="source.dwg"; read_report("report.json")'`
	tests := []struct {
		name, output, want string
		code               int
		err                error
	}{
		{"missing_report", "[stderr]\nFileNotFoundError: [Errno 2] No such file or directory: 'report.json'", "路径不存在", 1, nil},
		{"python_syntax", "[stderr]\nSyntaxError: unterminated string literal", "语法错误", 1, nil},
		{"python_indent", "[stderr]\nIndentationError: unindent does not match any outer indentation level", "语法错误", 1, nil},
		{"python_tabs", "[stderr]\nTabError: inconsistent use of tabs and spaces in indentation", "语法错误", 1, nil},
		{"shell_quotes", "[stderr]\nbash: unexpected EOF while looking for matching `\"'", "语法错误", 2, nil},
		{"permission", "[stderr]\nPermissionError: [Errno 13] Permission denied: 'report.json'", "权限不足", 1, nil},
		{"timeout", "", "命令执行超时", -1, errors.New("context deadline exceeded")},
		{"harbor_timeout", "[stderr]\nTrial command timed out after 15s", "命令执行超时", 124, nil},
		{"memory", "command memory budget exceeded", "超过作业内存预算", 137, nil},
		{"unrelated", "[stderr]\nValueError: invalid report schema", "命令以非零退出码结束", 1, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := analyzeShellFailure(command, tc.output, tc.code, tc.err)
			if !strings.Contains(got, tc.want) || strings.Contains(got, "闭源二进制") || strings.Contains(got, "不要再探测/安装") {
				t.Fatalf("wrong diagnosis for actual error %q: %s", tc.output, got)
			}
		})
	}
}

func TestShellFailureHarborBridgeErrorsDoNotInviteBlindReplay(t *testing.T) {
	tests := []struct {
		name, output, want, advice string
	}{
		{"http_500", "本地 Harbor 任务容器桥接返回 HTTP 500", "HTTP 5xx", "一次同桥只读探测"},
		{"unknown_exec", "[stderr]\nHarbor trial execution failed before returning a complete result (RuntimeError); command completion may be partial.", "结果未知", "禁止原样重试"},
		{"inactive_bridge", "Harbor 桥接未激活或会话已变化，操作未执行", "桥接失效", "停止本轮并报告"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := analyzeShellFailure("python3 analyze.py", tc.output, -1, nil)
			if !strings.Contains(got, tc.want) || !strings.Contains(got, tc.advice) || strings.Contains(got, "你可以修改命令后重试") {
				t.Fatalf("unsafe bridge guidance for %q: %s", tc.output, got)
			}
		})
	}
}

func TestShellFailurePythonTracebackGuidesTargetedRepair(t *testing.T) {
	for _, exception := range []string{"AttributeError", "AssertionError", "IndexError", "ValueError"} {
		t.Run(exception, func(t *testing.T) {
			output := "[stderr]\nTraceback (most recent call last):\n  File \"analyze.py\", line 42, in <module>\n    value = rows[index]\n" + exception + ": inconsistent input"
			got := analyzeShellFailure("python3 analyze.py", output, 1, nil)
			if !strings.Contains(got, "Python 运行时异常（"+exception+"）") || !strings.Contains(got, "最后一个调用帧") || !strings.Contains(got, "不要原样重跑同一假设") || !strings.Contains(got, "错误摘要: "+exception+": inconsistent input") {
				t.Fatalf("missing traceback-specific guidance for %s: %s", exception, got)
			}
		})
	}
	if got := analyzeShellFailure("python3 analyze.py", "ValueError: unrelated message", 1, nil); strings.Contains(got, "Python 运行时异常") {
		t.Fatalf("classified a non-traceback message as Python traceback: %s", got)
	}
}

func TestShellFailureDWGConverterDoesNotInventCapabilityFailure(t *testing.T) {
	tests := []struct{ command, output, want string }{
		{"/opt/aide/dwg/bin/dwg2dxf source.dwg", "[stderr]\ndwg2dxf: corrupt header", "命令以非零退出码结束"},
		{"dwg2dxf missing.dwg", "[stderr]\nNo such file or directory: missing.dwg", "路径不存在"},
		{"dwgwrite -o new.dwg new.dxf", "[stderr]\nbash: dwgwrite: command not found", "命令不存在"},
		{`python3 -c 'hashes={"libredwg.dwg":"sha"}; open("report.json")'`, "[stderr]\nNo such file or directory: report.json", "路径不存在"},
	}
	for _, tc := range tests {
		got := analyzeShellFailure(tc.command, tc.output, 1, nil)
		if !strings.Contains(got, tc.want) || strings.Contains(got, "无法直接生成或转换") {
			t.Fatalf("invented conversion failure for %q: %s", tc.command, got)
		}
	}
}

func TestShellFailureDebianOwnershipQueryUsesActualError(t *testing.T) {
	tests := []struct {
		name, command, output, want string
	}{
		{"unowned_path", "dpkg-query -S /opt/example/bin/tool", "[stderr]\ndpkg-query: no path found matching pattern /opt/example/bin/tool", "未找到匹配的文件归属"},
		{"unknown_package", "dpkg-query -W example", "[stderr]\ndpkg-query: no packages found matching example", "未找到匹配的软件包"},
		{"sudo_query", "sudo -n dpkg-query -S /opt/example", "[stderr]\ndpkg-query: no path found matching pattern /opt/example", "未找到匹配的文件归属"},
		{"permission", "dpkg-query -S /opt/example", "[stderr]\ndpkg-query: error: permission denied", "权限不足"},
		{"missing_command", "dpkg-query -S /opt/example", "[stderr]\nbash: dpkg-query: command not found", "命令不存在"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := analyzeShellFailure(tc.command, tc.output, 1, nil)
			if !strings.Contains(got, tc.want) || strings.Contains(got, "无法用 apt/sudo 安装") {
				t.Fatalf("wrong package query diagnosis: %s", got)
			}
		})
	}
}

func TestShellFailureBufferedPythonOutput(t *testing.T) {
	const traceback = "Traceback (most recent call last):\n  File \"<string>\", line 4, in <module>\n  File \"counter.py\", line 2, in update\n    counts += 1\nAttributeError: 'int' object has no attribute 'items'\n"
	for _, tc := range []struct{ name, output string }{
		{"buffered", traceback + "processed 3 rows\n"},
		{"summary", traceback + "summary: 3 entries\n"},
		{"separate_streams", "processed 3 rows\n[stderr]\n" + traceback},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := analyzeTerminalBenchShellFailure("python3 -I -S -B -c 'import collections'", tc.output, 1, nil)
			if !strings.Contains(got, "Python 运行时异常（AttributeError）") || !strings.Contains(got, "错误摘要: AttributeError: 'int' object has no attribute 'items'") {
				t.Errorf("missing AttributeError after buffered stdout")
			}
		})
	}
}

func TestShellFailurePythonTracebackBoundaries(t *testing.T) {
	const start = "Traceback (most recent call last):\n"
	const frame = "  File \"example.py\", line 4, in <module>\n"
	const trace = start + frame + "    value = parse(data)\nValueError: invalid input\n"
	for _, tc := range []struct{ name, output, want string }{
		{"chained", trace + "\nDuring handling of the above exception, another exception occurred:\n\n" + start + frame + "TypeError: expected a mapping\nprocessed 4 rows\n", "TypeError"},
		{"crlf", strings.ReplaceAll(trace+"batch: 5\n", "\n", "\r\n"), "ValueError"},
		{"later_log", trace + "Warning: unrelated summary\n", "ValueError"},
		{"no_marker", frame + "ValueError: unrelated\n", ""},
		{"no_frame", start + "ValueError: unrelated\n", ""},
		{"incomplete", start + frame + "    print(summary)\nrows: 5\nValueError: unrelated\n", ""},
		{"indented", start + frame + "    print('example')\n    ValueError: source line\n", ""},
		{"last_trace_incomplete", trace + start + frame, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, _ := pythonTracebackException(tc.output); got != tc.want {
				t.Errorf("exception %q, want %q", got, tc.want)
			}
		})
	}
	got := analyzeTerminalBenchShellFailure("python3 example.py", trace+"processed 4 rows\n", 124, errors.New("command timed out"))
	if !strings.Contains(got, "命令执行超时") || !strings.Contains(got, "不要提高时限或原样重跑") {
		t.Errorf("timeout evidence lost: %s", got)
	}
}

func TestShellFailurePythonExceptionWithoutMessage(t *testing.T) {
	const trace = "Traceback (most recent call last):\n  File \"example.py\", line 7, in check\n    assert count > 0\n    ^^^^^^^^^\n"
	for _, exception := range []string{"AssertionError", "ValueError", "RuntimeError", "example.CustomError"} {
		got := analyzeTerminalBenchShellFailure("python3 -I -S -B example.py", trace+exception+"\n", 1, nil)
		if !strings.Contains(got, "Python 运行时异常（"+exception+"）") || !strings.Contains(got, "错误摘要: "+exception+"\n") || strings.Contains(got, exception+": ") {
			t.Errorf("bare exception %s missing from diagnosis", exception)
		}
	}
	for _, output := range []string{
		"AssertionError\n",
		trace + "finished\nAssertionError\n",
		trace + "    AssertionError\n",
		trace + "AssertionError occurred\n",
	} {
		if name, _ := pythonTracebackException(output); name != "" {
			t.Errorf("non-exception line misclassified as %q", name)
		}
	}
}
