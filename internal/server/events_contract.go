package server

// eventsContract freezes the run/global event surface from
// proposals/p0-1-interface-inventory.md (§5B) before extraction.
//
// It deliberately stops at the fan-out seam: replay and the core event journal
// are separate types, and no method here may take a.mu (the current publish path
// only holds eventMu). streamEvent stays unexported until the exported RunEvent
// value type lands, so this contract is package-local on purpose.
type eventsContract interface {
	publishStream(taskID string, ev streamEvent)
	subscribeStream(taskID string) (<-chan streamEvent, func())
	finishStream(taskID, status, errMsg string)
	broadcastSessionsChanged(sessionID string)
	broadcastApprovalPolicy()
}

var _ eventsContract = (*App)(nil)
