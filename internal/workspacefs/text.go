package workspacefs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"path"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// 文本内容策略（R03）：工作区文本必须是 UTF-8 且不含 NUL。
// 这些错误文案同样直接透出给编辑器与工具调用方，需与既有实现逐字一致。
var (
	ErrBinaryContent   = errors.New("不支持二进制文件")
	ErrUTF16Incomplete = errors.New("JSON 文件的 UTF-16 编码不完整")
	ErrUTF16Invalid    = errors.New("JSON 文件包含无效的 UTF-16 字符")
	ErrJSONInvalidText = errors.New("JSON 文件包含无效文本")
)

// ValidateTextContent 对已落地的缓冲做零拷贝校验：非法 UTF-8 或含 NUL 即视为二进制。
func ValidateTextContent(b []byte) error {
	if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return ErrBinaryContent
	}
	return nil
}

// NormalizeJSONEncoding 接受带 BOM 的 UTF-16 JSON。JSON 正常是 UTF-8，但
// Windows 工具会写出 UTF-16LE/BE；这些文件的 NUL 字节不应让编辑器把它判成二进制。
// 返回的 UTF-8 字节是编辑器的规范表示（保存时按 UTF-8 写回，与文本文件契约一致）。
// 非 .json/.jsonl/.jsonc 或没有 BOM 时原样返回。
func NormalizeJSONEncoding(p string, b []byte) ([]byte, error) {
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
		return nil, ErrUTF16Incomplete
	}
	units := make([]uint16, len(data)/2)
	for i := range units {
		units[i] = order.Uint16(data[i*2 : i*2+2])
	}
	for i := 0; i < len(units); i++ {
		u := units[i]
		if u >= 0xd800 && u <= 0xdbff {
			if i+1 >= len(units) || units[i+1] < 0xdc00 || units[i+1] > 0xdfff {
				return nil, ErrUTF16Invalid
			}
			i++
		} else if u >= 0xdc00 && u <= 0xdfff {
			return nil, ErrUTF16Invalid
		}
	}
	decoded := []byte(string(utf16.Decode(units)))
	if !utf8.Valid(decoded) || bytes.IndexByte(decoded, 0) >= 0 {
		return nil, ErrJSONInvalidText
	}
	return decoded, nil
}

// ValidateTextFileContent 是工作区文本的完整内容策略入口：先按扩展名归一化编码，
// 再做 UTF-8/NUL 校验。读取、上传与提案预览都应走这一条路径。
func ValidateTextFileContent(p string, b []byte) ([]byte, error) {
	b, err := NormalizeJSONEncoding(p, b)
	if err != nil {
		return nil, err
	}
	if err := ValidateTextContent(b); err != nil {
		return nil, err
	}
	return b, nil
}
