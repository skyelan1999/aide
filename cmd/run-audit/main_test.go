package main

import (
	"encoding/json"
	"testing"
)

func decodeRun(t *testing.T, raw string) runRec {
	t.Helper()
	var run runRec
	if err := json.Unmarshal([]byte(raw), &run); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	return run
}

func TestClassifyAppliedCompletedRunPassesGate(t *testing.T) {
	run := decodeRun(t, `{"id":"3d43c5b0","status":"completed","applied":true,"files":[{}],"toolUses":[{}],
		"orchestrationEvents":[{"kind":"approval_wait","elapsedMillis":1200},{"kind":"model_request","elapsedMillis":300}]}`)
	v := classify(run)
	if v.Class != classCompletedApplied || !v.GatePass {
		t.Fatalf("class=%s gate=%v reason=%s", v.Class, v.GatePass, v.Reason)
	}
	if v.ApprovalWaitsMs != 1200 {
		t.Fatalf("approval wait must only sum approval_wait events, got %d", v.ApprovalWaitsMs)
	}
}

func TestClassifyFailedAndUnappliedRunsFailGate(t *testing.T) {
	failed := decodeRun(t, `{"id":"e2cc1a7f","status":"failed","error":"摘要三次输出均无法校验\n第二行"}`)
	v := classify(failed)
	if v.Class != classFailed || v.GatePass || v.Reason != "摘要三次输出均无法校验" {
		t.Fatalf("failed run: class=%s gate=%v reason=%q", v.Class, v.GatePass, v.Reason)
	}

	unapplied := decodeRun(t, `{"id":"c3c84b35","status":"completed","applied":false,"files":[{}],"toolUses":[{}]}`)
	if v := classify(unapplied); v.Class != classProposalUnapplied || v.GatePass {
		t.Fatalf("unapplied proposal must fail gate: %+v", v)
	}
}

func TestClassifyNoEffectAndRunningRuns(t *testing.T) {
	empty := decodeRun(t, `{"id":"aaaaaaaa","status":"completed"}`)
	if v := classify(empty); v.Class != classNoEffect || v.GatePass {
		t.Fatalf("no-effect run misclassified: %+v", v)
	}
	running := decodeRun(t, `{"id":"bbbbbbbb","status":"running","toolUses":[{}]}`)
	if v := classify(running); v.Class != classStillRunning || v.GatePass {
		t.Fatalf("running run must not gate-pass: %+v", v)
	}
}

func TestClassifyCompletedWriteWithoutFilesPassesGate(t *testing.T) {
	run := decodeRun(t, `{"id":"cccccccc","status":"completed","toolUses":[{}]}`)
	if v := classify(run); v.Class != classCompletedNoWrite || !v.GatePass {
		t.Fatalf("read-only completed run should pass gate: %+v", v)
	}
}
