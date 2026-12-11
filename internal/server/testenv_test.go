package server

import (
	"os"
	"path/filepath"
	"runtime"
)

// 测试进程统一把仓库内的 scripts/office 交给产品代码解析：officeScriptPath
// 只认 AIDE_OFFICE_SCRIPTS 或容器路径（/workspace、/opt），本地 go test
// 否则会报“脚本未找到”。生产容器已有固定路径，不受影响。
func init() {
	if os.Getenv("AIDE_OFFICE_SCRIPTS") != "" {
		return
	}
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(file)))
	dir := filepath.Join(root, "scripts", "office")
	if st, err := os.Stat(filepath.Join(dir, "office_artifact.py")); err == nil && !st.IsDir() {
		os.Setenv("AIDE_OFFICE_SCRIPTS", dir)
	}
}
