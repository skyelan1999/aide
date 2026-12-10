package server

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// These limits apply to external reference/plugin processing, not workspace
// text file reads or writes. Workspace text proposals have no fixed byte cap.
const maxExternalTextFile = 64 << 20
const maxPluginDocumentFile = 64 << 20

const maxReadSnapshotPreview = 16 << 10
const maxReadToolWindow = 48 << 10

type streamedTextWindow struct {
	Content    []byte
	Preview    []byte
	Hash       string
	Size       int64
	TotalLines int
	LineStart  int64
	LineEnd    int64
	ByteStart  int64
	ByteEnd    int64
	TooLarge   bool
}

// streamTextWindow hashes and validates the canonical UTF-8 text while keeping
// only the requested line or byte window in memory. JSON BOM-marked UTF-16 is
// converted incrementally, matching readText's canonical representation.
func streamTextWindow(p string, input io.Reader, lineOffset, lineLimit int, byteMode bool, byteOffset, byteLimit int64) (streamedTextWindow, error) {
	if err := safePath(p); err != nil {
		return streamedTextWindow{}, err
	}
	reader := bufio.NewReaderSize(input, 64<<10)
	jsonText := strings.EqualFold(path.Ext(p), ".json") || strings.EqualFold(path.Ext(p), ".jsonl") || strings.EqualFold(path.Ext(p), ".jsonc")
	var nextRune func() (rune, int, error)
	if jsonText {
		prefix, err := reader.Peek(2)
		if err == nil && (bytes.Equal(prefix, []byte{0xff, 0xfe}) || bytes.Equal(prefix, []byte{0xfe, 0xff})) {
			littleEndian := bytes.Equal(prefix, []byte{0xff, 0xfe})
			_, _ = reader.Discard(2)
			nextRune = func() (rune, int, error) {
				var pair [2]byte
				n, readErr := io.ReadFull(reader, pair[:])
				if readErr == io.EOF && n == 0 {
					return 0, 0, io.EOF
				}
				if readErr != nil {
					return 0, 0, errors.New("JSON 文件的 UTF-16 编码不完整")
				}
				unit := uint16(pair[0]) | uint16(pair[1])<<8
				if !littleEndian {
					unit = uint16(pair[0])<<8 | uint16(pair[1])
				}
				var value rune
				switch {
				case unit >= 0xd800 && unit <= 0xdbff:
					if _, err := io.ReadFull(reader, pair[:]); err != nil {
						return 0, 0, errors.New("JSON 文件包含无效的 UTF-16 字符")
					}
					low := uint16(pair[0]) | uint16(pair[1])<<8
					if !littleEndian {
						low = uint16(pair[0])<<8 | uint16(pair[1])
					}
					if low < 0xdc00 || low > 0xdfff {
						return 0, 0, errors.New("JSON 文件包含无效的 UTF-16 字符")
					}
					value = utf16.DecodeRune(rune(unit), rune(low))
				case unit >= 0xdc00 && unit <= 0xdfff:
					return 0, 0, errors.New("JSON 文件包含无效的 UTF-16 字符")
				default:
					value = rune(unit)
				}
				return value, utf8.RuneLen(value), nil
			}
		}
	}
	if nextRune == nil {
		nextRune = func() (rune, int, error) {
			value, size, err := reader.ReadRune()
			if err == nil && value == utf8.RuneError && size == 1 {
				return 0, 0, errors.New("不支持二进制文件")
			}
			return value, size, err
		}
	}
	if lineOffset < 0 {
		lineOffset = 0
	}
	if byteOffset < 0 {
		byteOffset = 0
	}
	if byteLimit <= 0 || byteLimit > maxReadToolWindow {
		byteLimit = maxReadToolWindow
	}
	requestedEnd := byteOffset + byteLimit
	if requestedEnd < byteOffset {
		requestedEnd = int64(^uint64(0) >> 1)
	}
	window := streamedTextWindow{ByteStart: byteOffset}
	if byteMode {
		window.ByteEnd = byteOffset
	}
	buffer := bytes.NewBuffer(make([]byte, 0, maxReadToolWindow))
	tooLarge := false
	hasher := sha256.New()
	lineIndex := 0
	lastWasNewline := false
	for {
		value, _, err := nextRune()
		if err == io.EOF {
			break
		}
		if err != nil {
			return streamedTextWindow{}, err
		}
		if value == 0 {
			return streamedTextWindow{}, errors.New("不支持二进制文件")
		}
		var encoded [utf8.UTFMax]byte
		n := utf8.EncodeRune(encoded[:], value)
		chunk := encoded[:n]
		if _, err := hasher.Write(chunk); err != nil {
			return streamedTextWindow{}, err
		}
		start, end := window.Size, window.Size+int64(n)
		window.Size = end
		if len(window.Preview) < maxReadSnapshotPreview {
			keep := min(n, maxReadSnapshotPreview-len(window.Preview))
			window.Preview = append(window.Preview, chunk[:keep]...)
		}
		if byteMode {
			if end > byteOffset && start < requestedEnd {
				if buffer.Len()+n > maxReadToolWindow+utf8.UTFMax {
					tooLarge = true
				} else if !tooLarge {
					if buffer.Len() == 0 {
						window.ByteStart = start
					}
					buffer.Write(chunk)
					window.ByteEnd = end
				}
			}
		} else {
			selectedLine := lineIndex >= lineOffset && (lineLimit <= 0 || lineIndex-lineOffset < lineLimit)
			if selectedLine {
				if window.LineEnd == 0 && lineIndex == lineOffset {
					window.LineStart = start
				}
				window.LineEnd = end
				if buffer.Len()+n > maxReadToolWindow {
					tooLarge = true
					buffer.Reset()
				} else if !tooLarge {
					buffer.Write(chunk)
				}
			}
		}
		if value == '\n' {
			lineIndex++
			lastWasNewline = true
		} else {
			lastWasNewline = false
		}
	}
	window.TotalLines = lineIndex
	if window.Size > 0 && !lastWasNewline {
		window.TotalLines++
	}
	if window.LineStart > window.Size {
		window.LineStart = window.Size
	}
	if window.LineEnd == 0 && lineOffset >= window.TotalLines {
		window.LineStart = window.Size
		window.LineEnd = window.Size
	}
	window.Hash = hex.EncodeToString(hasher.Sum(nil))
	window.TooLarge = tooLarge
	if !tooLarge {
		window.Content = buffer.Bytes()
	}
	if byteMode && window.ByteStart > window.Size {
		window.ByteStart = window.Size
		window.ByteEnd = window.Size
	}
	return window, nil
}

func readTextWindowWithOpener(p string, openFile func(string) (*os.File, error), lineOffset, lineLimit int, byteMode bool, byteOffset, byteLimit int64) (streamedTextWindow, error) {
	if err := safePath(p); err != nil {
		return streamedTextWindow{}, err
	}
	f, err := openFile(p)
	if err != nil {
		return streamedTextWindow{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return streamedTextWindow{}, err
	}
	if !info.Mode().IsRegular() {
		return streamedTextWindow{}, errors.New("只支持普通文本文件")
	}
	window, err := streamTextWindow(p, f, lineOffset, lineLimit, byteMode, byteOffset, byteLimit)
	if err != nil {
		return streamedTextWindow{}, err
	}
	after, err := f.Stat()
	if err != nil || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
		return streamedTextWindow{}, errors.New("读取期间文件发生变化，请重新读取")
	}
	return window, nil
}

func safePath(p string) error {
	if p == "" || strings.Contains(p, "\\") || strings.HasPrefix(p, "/") {
		return errors.New("需要工作区内的相对路径")
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." || part == ".git" || part == ".data" || part == ".aide-data" || part == ".env" || part == "docker-images" {
			return errors.New("路径不可访问")
		}
	}
	return nil
}
func hash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// validateTextContent 统一文本内容策略（R03）：UTF-8、无 NUL。
// 入参均为已落地的 []byte/string 缓冲（HTTP 已解码、文件已读入），此处做零拷贝校验，
// 不再 string(b) 复制一份大缓冲。
func validateTextContent(b []byte) error {
	if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return errors.New("不支持二进制文件")
	}
	return nil
}

// normalizeJSONEncoding accepts BOM-marked UTF-16 JSON as text. JSON is
// ordinarily UTF-8, but Windows tools can emit UTF-16LE/BE; the NUL bytes in
// those files must not make the editor classify them as binary. The returned
// UTF-8 bytes are the canonical editor representation (saving such a file
// writes UTF-8, matching the rest of the text-file contract).
func normalizeJSONEncoding(p string, b []byte) ([]byte, error) {
	ext := strings.ToLower(path.Ext(p))
	if ext != ".json" && ext != ".jsonl" && ext != ".jsonc" {
		return b, nil
	}
	var order binary.ByteOrder
	data := b
	switch {
	case bytes.HasPrefix(b, []byte{0xff, 0xfe}):
		order, data = binary.LittleEndian, b[2:]
	case bytes.HasPrefix(b, []byte{0xfe, 0xff}):
		order, data = binary.BigEndian, b[2:]
	default:
		return b, nil
	}
	if len(data)%2 != 0 {
		return nil, errors.New("JSON 文件的 UTF-16 编码不完整")
	}
	units := make([]uint16, len(data)/2)
	for i := range units {
		units[i] = order.Uint16(data[i*2 : i*2+2])
	}
	for i := 0; i < len(units); i++ {
		u := units[i]
		if u >= 0xd800 && u <= 0xdbff {
			if i+1 >= len(units) || units[i+1] < 0xdc00 || units[i+1] > 0xdfff {
				return nil, errors.New("JSON 文件包含无效的 UTF-16 字符")
			}
			i++
		} else if u >= 0xdc00 && u <= 0xdfff {
			return nil, errors.New("JSON 文件包含无效的 UTF-16 字符")
		}
	}
	decoded := []byte(string(utf16.Decode(units)))
	if !utf8.Valid(decoded) || bytes.IndexByte(decoded, 0) >= 0 {
		return nil, errors.New("JSON 文件包含无效文本")
	}
	return decoded, nil
}

func validateTextFileContent(p string, b []byte) ([]byte, error) {
	b, err := normalizeJSONEncoding(p, b)
	if err != nil {
		return nil, err
	}
	if err := validateTextContent(b); err != nil {
		return nil, err
	}
	return b, nil
}

func readText(root *os.Root, p string) ([]byte, error) {
	return readTextWithOpener(p, root.Open)
}

func readTextWithOpener(p string, openFile func(string) (*os.File, error)) ([]byte, error) {
	if err := safePath(p); err != nil {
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
		return nil, errors.New("只支持普通文本文件")
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	return validateTextFileContent(p, b)
}

// readTextLines 按行流式读取（模型 read_file 工具的分段模式）。
// offset 为 0 起始行号，limit 为最多返回行数（<=0 表示读到 EOF）。
// 全程只缓冲目标窗口，逐行扫描时同时检测整个文件是否含 NUL（二进制拒绝），
// 对返回窗口做 UTF-8 校验。返回：窗口内容、文件总行数。
func readTextLines(root *os.Root, p string, offset, limit int) ([]byte, int, error) {
	return readTextLinesWithOpener(p, offset, limit, root.Open)
}

func readTextLinesWithOpener(p string, offset, limit int, openFile func(string) (*os.File, error)) ([]byte, int, error) {
	if ext := strings.ToLower(path.Ext(p)); ext == ".json" || ext == ".jsonl" || ext == ".jsonc" {
		b, err := readTextWithOpener(p, openFile)
		if err != nil {
			return nil, 0, err
		}
		lines := bytes.Split(b, []byte{'\n'})
		if len(lines) > 0 && len(lines[len(lines)-1]) == 0 && len(b) > 0 && b[len(b)-1] == '\n' {
			lines = lines[:len(lines)-1]
		}
		start := max(0, offset)
		if start > len(lines) {
			start = len(lines)
		}
		end := len(lines)
		if limit > 0 && start+limit < end {
			end = start + limit
		}
		return bytes.Join(lines[start:end], []byte{'\n'}), len(lines), nil
	}
	if err := safePath(p); err != nil {
		return nil, 0, err
	}
	f, err := openFile(p)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, errors.New("只支持普通文本文件")
	}
	if offset < 0 {
		offset = 0
	}
	br := bufio.NewReaderSize(f, 64<<10)
	total := 0
	var out bytes.Buffer
	sawNUL := false
	for {
		line, rerr := br.ReadBytes('\n')
		if len(line) > 0 {
			total++
			if bytes.IndexByte(line, 0) >= 0 {
				sawNUL = true
			}
			if total > offset && (limit <= 0 || total-offset <= limit) {
				out.Write(line)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, 0, rerr
		}
	}
	if sawNUL {
		return nil, 0, errors.New("不支持二进制文件")
	}
	if out.Len() > 0 && !utf8.Valid(out.Bytes()) {
		return nil, 0, errors.New("不支持二进制文件")
	}
	return out.Bytes(), total, nil
}

// readTextRange 按字节区间读取（GET /api/file 的懒加载分段模式）。
// off/limit 为字节偏移与长度（limit<=0 表示读到文件尾）。
// 返回窗口内容与文件总字节数；对窗口做 NUL/UTF-8 校验。
func readTextRange(root *os.Root, p string, off, limit int64) ([]byte, int64, error) {
	if ext := strings.ToLower(path.Ext(p)); ext == ".json" || ext == ".jsonl" || ext == ".jsonc" {
		b, err := readText(root, p)
		if err != nil {
			return nil, 0, err
		}
		size := int64(len(b))
		if off < 0 {
			off = 0
		}
		if off > size {
			off = size
		}
		end := size
		if limit > 0 && off+limit < end {
			end = off + limit
		}
		for off > 0 && off < size && !utf8.RuneStart(b[off]) {
			off++
		}
		for end < size && !utf8.RuneStart(b[end]) {
			end++
		}
		return b[off:end], size, nil
	}
	if err := safePath(p); err != nil {
		return nil, 0, err
	}
	f, err := root.Open(p)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, errors.New("只支持普通文本文件")
	}
	size := info.Size()
	if off < 0 {
		off = 0
	}
	if off > size {
		off = size
	}
	if limit <= 0 || off+limit > size {
		limit = size - off
	}
	b := make([]byte, limit)
	n, rerr := f.ReadAt(b, off)
	if rerr != nil && rerr != io.EOF {
		return nil, 0, rerr
	}
	b = b[:n]
	if bytes.IndexByte(b, 0) >= 0 {
		return nil, 0, errors.New("不支持二进制文件")
	}
	if !utf8.Valid(b) {
		return nil, 0, errors.New("不支持二进制文件")
	}
	return b, size, nil
}

// Raw file readers validate ordinary-file access but impose no fixed byte cap.
// HTTP preview and transfer paths stream large files instead of using this
// compatibility byte-slice helper.

// readRawBytes 返回文件的原始字节，不做 UTF-8/文本校验（供 /api/file/raw 查看器使用）。
func readRawBytes(root *os.Root, p string) ([]byte, error) {
	return readRawBytesWithOpener(p, root.Open)
}

func readRawBytesWithOpener(p string, openFile func(string) (*os.File, error)) ([]byte, error) {
	if err := safePath(p); err != nil {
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
		return nil, errors.New("只支持普通文件")
	}
	return io.ReadAll(f)
}
