package server

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Image receipts describe the exact raster returned by the tool. They never
// establish what the model saw, what the image means, or permission to run code.
type terminalBenchImageReceipt struct {
	Path           string `json:"path"`
	SourceSHA256   string `json:"sourceSHA256"`
	RenderedSHA256 string `json:"renderedSHA256"`
	SourceWidth    int    `json:"sourceWidth"`
	SourceHeight   int    `json:"sourceHeight"`
	RenderedWidth  int    `json:"renderedWidth"`
	RenderedHeight int    `json:"renderedHeight"`
	Crop           struct {
		X      int `json:"x"`
		Y      int `json:"y"`
		Width  int `json:"width"`
		Height int `json:"height"`
	} `json:"crop"`
	Coverage     string `json:"coverage"`
	TextEvidence string `json:"textEvidence,omitempty"`
}

func (r terminalBenchImageReceipt) coversSource() bool {
	c := r.Crop
	return c.X == 0 && c.Y == 0 && c.Width == r.SourceWidth && c.Height == r.SourceHeight
}

func terminalBenchParseImageReceipt(use ToolUse) (terminalBenchImageReceipt, bool) {
	var receipt terminalBenchImageReceipt
	var args struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
		Crop   *struct {
			X      int `json:"x"`
			Y      int `json:"y"`
			Width  int `json:"width"`
			Height int `json:"height"`
		} `json:"crop"`
	}
	if use.Tool != "view_image" || use.Who == "sub" || len(use.Args) > 4096 || len(use.Result) > 4096 ||
		json.Unmarshal([]byte(use.Args), &args) != nil || json.Unmarshal([]byte(use.Result), &receipt) != nil {
		return receipt, false
	}
	p, err := benchPath(args.Path)
	c := receipt.Crop
	if err != nil || p != args.Path || p != receipt.Path || len(p) > 1024 ||
		!validOutputLimitHash(receipt.SourceSHA256) || !validOutputLimitHash(receipt.RenderedSHA256) ||
		args.SHA256 != "" && args.SHA256 != receipt.SourceSHA256 ||
		receipt.Coverage != "only the returned crop; source pixels unchanged" ||
		receipt.SourceWidth <= 0 || receipt.SourceHeight <= 0 ||
		receipt.SourceWidth > imageViewMaxDimension || receipt.SourceHeight > imageViewMaxDimension ||
		c.X < 0 || c.Y < 0 || c.Width <= 0 || c.Height <= 0 ||
		c.X > receipt.SourceWidth-c.Width || c.Y > receipt.SourceHeight-c.Height ||
		receipt.RenderedWidth <= 0 || receipt.RenderedHeight <= 0 ||
		receipt.RenderedWidth > c.Width || receipt.RenderedHeight > c.Height {
		return receipt, false
	}
	if args.Crop == nil {
		if c.X != 0 || c.Y != 0 || c.Width != receipt.SourceWidth || c.Height != receipt.SourceHeight {
			return receipt, false
		}
	} else if c.X != args.Crop.X || c.Y != args.Crop.Y || c.Width != args.Crop.Width || c.Height != args.Crop.Height {
		return receipt, false
	}
	return receipt, true
}

// Keep only recent receipts for the one image mentioned by the proposed
// command. Any potentially mutating tool ends the evidence window. A full view
// is preferred, followed by distinct recent crops of the same source version.
func terminalBenchImageReviewEvidence(task *Task, command string) string {
	if task == nil || !task.TerminalBenchBridgeRequired {
		return ""
	}
	p, unique := benchSingleImageMention(command)
	if !unique || p == "" {
		return ""
	}
	var full, crops []string
	seen := map[string]bool{}
	source := ""
history:
	for i, n := len(task.ToolUses)-1, 0; i >= 0 && n < terminalBenchReviewEvidenceMaxCandidates; i, n = i-1, n+1 {
		use := task.ToolUses[i]
		if use.Who == "sub" {
			break history
		}
		switch use.Tool {
		case "read_file", "update_plan":
			continue
		case "view_image":
		default:
			break history
		}
		receipt, ok := terminalBenchParseImageReceipt(use)
		if !ok || receipt.Path != p {
			continue
		}
		if source == "" {
			source = receipt.SourceSHA256
		}
		if source != receipt.SourceSHA256 {
			continue
		}
		data, err := json.Marshal(receipt)
		if err != nil {
			continue
		}
		key := string(data)
		if seen[key] {
			continue
		}
		seen[key] = true
		if receipt.coversSource() {
			if len(full) < 1 {
				full = append(full, key)
			}
		} else if len(crops) < 2 {
			crops = append(crops, key)
		}
	}
	lines := append(full, crops...)
	if len(lines) == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString("Historical view_image receipts (returned raster and crop only; no proof of interpretation, current file state, or execution permission):\n")
	for _, line := range lines {
		fmt.Fprintf(&out, "view_image receipt %s\n", line)
	}
	if out.Len() > 4096 {
		return ""
	}
	return out.String()
}
