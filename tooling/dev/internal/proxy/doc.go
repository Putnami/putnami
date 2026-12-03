// Package proxy gives every member of a served system a stable local address
// and a person one front door per worktree to reach them by name.
//
// It holds the machine's serve state under the Putnami home:
//
//	serve/allocate.lock             the machine allocation lock
//	serve/worktrees/<key>.json      one record per worktree that served
//	serve/worktrees/<key>.lock      the worktree lock of its primary run
//
// where <key> is the first eight hexadecimal digits of the SHA-256 of the
// worktree's root. Open takes the worktree lock, Worktree.Allocate chooses the
// ports in one step under the allocation lock, and Worktree.Collect removes the
// records of worktrees that no longer exist. ListenMember opens a member's
// stable address, ListenFront the worktree's front proxy, and DeriveNames the
// names the front proxy routes by. Member.ReloadPages makes a member's address
// reload the pages a browser opens on it each time Member.Serving says the
// member serves again.
//
// The package depends on no serve supervisor, so any host can run it.
package proxy
