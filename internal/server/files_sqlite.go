package server

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// ===== SQLite 查看器 API（自 files.go 拆出，内容与顺序不变）=====

// ===== SQLite 查看器 API =====

// isSqlitePath 判断是否为 SQLite 数据库文件
func isSqlitePath(pth string) bool {
	return strings.HasSuffix(strings.ToLower(pth), ".db") ||
		strings.HasSuffix(strings.ToLower(pth), ".sqlite") ||
		strings.HasSuffix(strings.ToLower(pth), ".sqlite3")
}

// resolveSqlitePath 解析 sqlite 文件，读取内容并写到临时文件，返回临时文件路径
func (a *App) resolveSqlitePath(r *http.Request) (string, error) {
	pth := r.URL.Query().Get("path")
	if err := safePath(pth); err != nil {
		return "", err
	}
	if srcID := r.URL.Query().Get("source"); srcID != "" {
		return "", errors.New("引用暂不支持 SQLite")
	}
	root, err := a.root(r.URL.Query().Get("root"))
	if err != nil {
		return "", err
	}
	b, err := readRawBytes(root, pth)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp("", "aide-sqlite-*.db")
	if err != nil {
		return "", err
	}
	defer tmp.Close()
	if _, err := tmp.Write(b); err != nil {
		// 提前 return 时调用方的 defer os.Remove(tmpPath) 不会执行，需在此清理，
		// 避免磁盘满/配额失败时临时 db 残留在系统 temp 目录。
		os.Remove(tmp.Name())
		return "", err
	}
	return tmp.Name(), nil
}

// sqliteListTables 返回 sqlite 数据库的表列表
func (a *App) sqliteListTables(w http.ResponseWriter, r *http.Request) {
	tmpPath, err := a.resolveSqlitePath(r)
	if err != nil {
		fail(w, 400, err)
		return
	}
	defer os.Remove(tmpPath)
	// 用 python3 sqlite3 读取表列表
	cmd := exec.Command("python3", "-c", `
import sqlite3, sys, json
db = sqlite3.connect(sys.argv[1])
cur = db.cursor()
cur.execute("SELECT name FROM sqlite_master WHERE type='table' ORDER BY name")
tables = [r[0] for r in cur.fetchall()]
result = []
for t in tables:
    cur.execute(f"SELECT COUNT(*) FROM [{t}]")
    count = cur.fetchone()[0]
    result.append({"name": t, "rows": count})
db.close()
print(json.dumps(result))
`, tmpPath)
	out, err := cmd.Output()
	if err != nil {
		fail(w, 500, fmt.Errorf("读取 sqlite 失败: %w", err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(out)
}

// sqliteQueryData 返回指定表的数据
func (a *App) sqliteQueryData(w http.ResponseWriter, r *http.Request) {
	table := r.URL.Query().Get("table")
	if table == "" {
		fail(w, 400, errors.New("缺少 table 参数"))
		return
	}
	limit := r.URL.Query().Get("limit")
	if limit == "" {
		limit = "100"
	}
	offset := r.URL.Query().Get("offset")
	if offset == "" {
		offset = "0"
	}
	pageSize, limitErr := strconv.Atoi(limit)
	pageOffset, offsetErr := strconv.ParseInt(offset, 10, 64)
	if limitErr != nil || pageSize < 1 || pageSize > 1000 || offsetErr != nil || pageOffset < 0 {
		fail(w, http.StatusBadRequest, errors.New("invalid sqlite pagination: limit must be 1..1000 and offset a non-negative integer"))
		return
	}
	limit = strconv.Itoa(pageSize)
	offset = strconv.FormatInt(pageOffset, 10)
	tmpPath, err := a.resolveSqlitePath(r)
	if err != nil {
		fail(w, 400, err)
		return
	}
	defer os.Remove(tmpPath)
	// 用 python3 sqlite3 读取表数据
	cmd := exec.Command("python3", "-c", `
import sqlite3, sys, json
db = sqlite3.connect(sys.argv[1])
db.row_factory = sqlite3.Row
cur = db.cursor()
# 获取列名
cur.execute(f"PRAGMA table_info([{sys.argv[2]}])")
cols = [{"name": r[1], "type": r[2]} for r in cur.fetchall()]
# 获取数据
cur.execute(f"SELECT * FROM [{sys.argv[2]}] LIMIT ? OFFSET ?", (int(sys.argv[3]), int(sys.argv[4])))
rows = [dict(r) for r in cur.fetchall()]
# 获取总行数
cur.execute(f"SELECT COUNT(*) FROM [{sys.argv[2]}]")
total = cur.fetchone()[0]
db.close()
print(json.dumps({"columns": cols, "rows": rows, "total": total}))
`, tmpPath, table, limit, offset)
	out, err := cmd.Output()
	if err != nil {
		fail(w, 500, fmt.Errorf("查询 sqlite 失败: %w", err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(out)
}
