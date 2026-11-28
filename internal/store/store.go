// Package store owns a skill's authoritative database and its publication
// protocol.
//
// A skill directory holds three durable things: the .libravdb that carries
// the published revisions, the draft.json that stages unpublished edits, and
// the content-addressed object store that holds resource bytes by hash.
//
// Publication spans all three and cannot be one atomic operation, so it is
// written as a recoverable protocol: stage objects, journal the intent,
// commit the database in a single epoch transaction, then update the
// registry under its own lock. A crash at any point leaves a journal that
// the next command reconciles.
package store
