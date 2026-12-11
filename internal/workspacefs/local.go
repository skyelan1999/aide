package workspacefs

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
)

// maxDirEntries 与既有实现一致：单次列目录最多 2000 项。
const maxDirEntries = 2000

// ErrNotRegularFile 只读普通文件；目录、管道、设备一律拒绝。
var ErrNotRegularFile = errors.New("只支持普通文本文件")

// Entry 是一条安全的目录项。Path 是相对传入目录的斜杠路径
// （path.Join(dir, name)），Unix 元数据在缺少账号信息或非 Linux 平台为 nil。
type Entry struct {
	Name string
	Path string
	Dir  bool
	Unix *UnixMetadata
}

// Reader 是本地根上的只读面。server 侧的门面（workspaceStatExists、
// listLocalDir 等）在本地分支转调它；远程分支不经过本接口。
type Reader interface {
	ReadText(p string) ([]byte, error)
	Stat(p string) (fs.FileInfo, error)
	Exists(p string) bool
	List(p string) ([]Entry, error)
}

// FS 是 Reader 在单个 os.Root 上的实现。根句柄由调用方持有：
// 工作区切换时 server 替换自己的根，本对象随旧的根一起丢弃。
type FS struct{ root *os.Root }

// New 把已打开的根包装成只读视图。
func New(root *os.Root) *FS { return &FS{root: root} }

var _ Reader = (*FS)(nil)

// ReadText 见 ReadText。
func (f *FS) ReadText(p string) ([]byte, error) { return ReadText(f.root, p) }

// Stat 见 Stat。
func (f *FS) Stat(p string) (fs.FileInfo, error) { return Stat(f.root, p) }

// Exists 见 Exists。
func (f *FS) Exists(p string) bool { return Exists(f.root, p) }

// List 见 List。
func (f *FS) List(p string) ([]Entry, error) { return List(f.root, p) }

// ReadText 在校验路径策略后读取一个普通文本文件，并套用文本内容策略。
// 顺序不可调换：先 CleanRel 拒绝 ../保留目录，再交给根句柄打开。
func ReadText(root *os.Root, p string) ([]byte, error) { return ReadTextWith(p, root.Open) }

// ReadTextWith 允许调用方替换打开函数（测试注入用），其余步骤与 ReadText 相同。
func ReadTextWith(p string, openFile func(string) (*os.File, error)) ([]byte, error) {
	if err := CleanRel(p); err != nil {
		return nil, err
	}
	f, err := openFile(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrNotRegularFile
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	return ValidateTextFileContent(p, b)
}

// Stat 直接交给根句柄：越界由 os.Root 在系统调用层拒绝，这里不重复做词法校验，
// 以保持与既有 workspaceStatExists/文件属性路径完全一致的行为。
func Stat(root *os.Root, p string) (fs.FileInfo, error) { return root.Stat(p) }

// Exists 是 Stat 的布尔形式：存在即可读元数据，不区分文件与目录。
func Exists(root *os.Root, p string) bool {
	_, err := root.Stat(p)
	return err == nil
}

// List 打开目录并读取至多 maxDirEntries 条目录项，再按 Entries 的规则过滤与排序。
// 打开失败与读取失败都原样返回，由调用方决定是否降级（例如 Docker Desktop
// 的 drvfs 根目录回退），本包不内置任何平台回退。
func List(root *os.Root, p string) ([]Entry, error) {
	f, err := root.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(maxDirEntries)
	if err != nil && err != io.EOF {
		return nil, err
	}
	return Entries(entries, p), nil
}

// Entries 把 os 目录项转换为前端可用的安全列表：
//   - 命中路径策略（CleanRel）或 .DS_Store 的项丢弃；
//   - 符号链接一律丢弃（不跟随）；
//   - 目录优先，其次按名字升序。
func Entries(dirEntries []os.DirEntry, dir string) []Entry {
	entries := make([]Entry, 0, len(dirEntries))
	readUnix := newUnixReader()
	for _, e := range dirEntries {
		ep := path.Join(dir, e.Name())
		if CleanRel(ep) != nil || strings.HasPrefix(e.Name(), ".DS_Store") {
			continue
		}
		if e.Type()&os.ModeSymlink != 0 {
			continue
		}
		entries = append(entries, Entry{
			Name: e.Name(),
			Path: ep,
			Dir:  e.IsDir(),
			Unix: readUnix(e),
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Dir != entries[j].Dir {
			return entries[i].Dir
		}
		return entries[i].Name < entries[j].Name
	})
	return entries
}
