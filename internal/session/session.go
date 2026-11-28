// Package session owns durable workflow sessions.
//
// A session is a cursor over one published revision of one skill. It pins the
// skill's identity and LSN at the moment it starts, so a later publication
// cannot change what an active run sees. Session state lives in its own file
// under the storage root, guarded by a per-session lock, and every mutation
// is a compare-and-set on the session's revision.
//
// There is no implicit "current session". A caller names the session it
// means, so parallel agents never collide.
package session
