package workspacefs

import (
	"bytes"
	"errors"
	"testing"
)

func TestValidateTextContent(t *testing.T) {
	if err := ValidateTextContent([]byte("hello 世界")); err != nil {
		t.Fatalf("utf8 text rejected: %v", err)
	}
	if err := ValidateTextContent([]byte{'a', 0x00, 'b'}); !errors.Is(err, ErrBinaryContent) {
		t.Fatalf("NUL payload err = %v, want ErrBinaryContent", err)
	}
	if err := ValidateTextContent([]byte{0xff, 0xfe, 0xfd}); !errors.Is(err, ErrBinaryContent) {
		t.Fatalf("invalid utf8 err = %v, want ErrBinaryContent", err)
	}
}

func TestNormalizeJSONEncoding(t *testing.T) {
	// UTF-16LE BOM + "hi"
	le := []byte{0xff, 0xfe, 'h', 0, 'i', 0}
	got, err := NormalizeJSONEncoding("data.json", le)
	if err != nil || string(got) != "hi" {
		t.Fatalf("utf16le json = %q,%v", got, err)
	}

	// 非 JSON 扩展名保持原样（即使带 BOM 也不解析）
	raw := []byte{0xff, 0xfe, 'h', 0}
	got, err = NormalizeJSONEncoding("notes.txt", raw)
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("non-json passthrough = %v,%v", got, err)
	}

	// 奇数长度
	if _, err := NormalizeJSONEncoding("a.jsonl", []byte{0xff, 0xfe, 'h'}); !errors.Is(err, ErrUTF16Incomplete) {
		t.Fatalf("odd utf16 err = %v, want ErrUTF16Incomplete", err)
	}

	// 孤立高位代理
	lone := []byte{0xff, 0xfe, 0x00, 0xd8}
	if _, err := NormalizeJSONEncoding("a.json", lone); !errors.Is(err, ErrUTF16Invalid) {
		t.Fatalf("lone surrogate err = %v, want ErrUTF16Invalid", err)
	}
}

func TestValidateTextFileContent(t *testing.T) {
	le := []byte{0xff, 0xfe, '{', 0, '}', 0}
	got, err := ValidateTextFileContent("cfg.json", le)
	if err != nil || string(got) != "{}" {
		t.Fatalf("json normalization = %q,%v", got, err)
	}
	if _, err := ValidateTextFileContent("bin.md", []byte{0x00}); !errors.Is(err, ErrBinaryContent) {
		t.Fatalf("binary md err = %v, want ErrBinaryContent", err)
	}
}
