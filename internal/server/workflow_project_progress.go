package server

import (
	"crypto/sha256"
	"encoding/json"
	"io"
	"path"
	"path/filepath"
	"strings"
)

const (
	projectReadNudgeAfter = 3
	projectReadPauseAfter = 8
	projectWorkNudgeAfter = 12
	projectWorkPauseAfter = 32
)

type projectReadState struct {
	full        bool
	fullDigest  [sha256.Size]byte
	fullReads   int
	failures    int
	pages       map[[2]int]projectReadPage
	inspections map[string]projectReadPage
}

type projectReadPage struct {
	digest [sha256.Size]byte
	reads  int
}

// Only a new, valid PP proposal counts as delivery progress. Tool names and
// command arguments alone can change while an agent keeps investigating.
func projectProposalFingerprint(files []Change) ([sha256.Size]byte, bool) {
	h := sha256.New()
	found := false
	for _, f := range files {
		if f.Applied || !strings.EqualFold(filepath.Ext(f.Path), ".pp") || !validProjectFile([]byte(f.Content)) {
			continue
		}
		found = true
		io.WriteString(h, f.Source+"\x00"+f.Path+"\x00")
		io.WriteString(h, f.Content)
	}
	var digest [sha256.Size]byte
	copy(digest[:], h.Sum(nil))
	return digest, found
}

type projectReadProgress map[string]*projectReadState

// A full project contains every page. Changing limit or offset after opening
// it again does not add information. Failed opens are counted by target too.
func (p projectReadProgress) observe(call ToolCall, result string, ok bool) (int, bool) {
	if !strings.HasSuffix(call.Function.Name, "_open") {
		return 0, false
	}
	var args struct {
		Path           string `json:"path"`
		FileSource     string `json:"fileSource"`
		IncludeProject bool   `json:"includeProject"`
		Offset         int    `json:"offset"`
		Limit          int    `json:"limit"`
		Inspect        *struct {
			Scope    string `json:"scope"`
			Pointer  string `json:"pointer"`
			Offset   int    `json:"offset"`
			Limit    int    `json:"limit"`
			MaxChars int    `json:"maxChars"`
		} `json:"inspect"`
	}
	if json.Unmarshal([]byte(call.Function.Arguments), &args) != nil || !strings.EqualFold(path.Ext(args.Path), ".pp") {
		return 0, false
	}
	source := args.FileSource
	if source == "" {
		source = "workspace"
	}
	key := call.Function.Name + "\x00" + source + "\x00" + path.Clean(args.Path)
	state := p[key]
	if state == nil {
		state = &projectReadState{pages: make(map[[2]int]projectReadPage)}
		p[key] = state
	}
	if !ok || strings.HasPrefix(strings.TrimSpace(result), "错误：") {
		state.failures++
		return state.failures, true
	}
	state.failures = 0
	// Each inspected field and page adds information even if the complete
	// project was opened earlier. Repeated reads of the same page still count.
	if args.Inspect != nil {
		if state.inspections == nil {
			state.inspections = make(map[string]projectReadPage)
		}
		encoded, _ := json.Marshal(args.Inspect)
		key := string(encoded)
		digest := sha256.Sum256([]byte(result))
		page := state.inspections[key]
		if page.reads == 0 || page.digest != digest {
			page = projectReadPage{digest: digest}
		}
		page.reads++
		state.inspections[key] = page
		return page.reads, true
	}
	if args.IncludeProject {
		// Compare the project itself so a changed source can be read again.
		var response struct {
			Project json.RawMessage `json:"project"`
		}
		if json.Unmarshal([]byte(result), &response) == nil && len(response.Project) > 0 {
			digest := sha256.Sum256(response.Project)
			if !state.full || digest != state.fullDigest {
				state.full, state.fullDigest, state.fullReads = true, digest, 1
				return 1, true
			}
		}
	}
	if state.full {
		state.fullReads++
		return state.fullReads, true
	}
	pageKey := [2]int{args.Offset, args.Limit}
	digest := sha256.Sum256([]byte(result))
	page := state.pages[pageKey]
	if page.reads == 0 || page.digest != digest {
		page = projectReadPage{digest: digest}
	}
	page.reads++
	state.pages[pageKey] = page
	return page.reads, true
}
