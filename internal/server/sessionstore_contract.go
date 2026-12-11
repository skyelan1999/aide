package server

import "context"

// sessionStoreContract freezes the read-first slice of the session store from
// proposals/p0-1-interface-inventory.md (§5C).
//
// Deliberately excluded until the lock model is decided: assignSessionNumber,
// resolveSessionRef*, forgetLiveSessionLocked, startupSessions/lazySessionMode,
// and every write path that relies on callers already holding a.mu. save is
// included because it is the persistence anchor (134 call sites), but the
// contract only fixes its signature; it does not move lock ownership.
type sessionStoreContract interface {
	sessionLocked(id string) *Session
	save(s *Session) error
	ensureSessionHistory(ctx context.Context, id string) error
	sessionBodiesLocked() map[string]*Session
	removeSessionFiles(id string)
}

var _ sessionStoreContract = (*App)(nil)
