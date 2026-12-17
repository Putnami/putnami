//go:build !linux

package stacks

// listenerOwnerOf answers listenerUnknown: off Linux, no file tells which
// process holds a listening socket.
func listenerOwnerOf(int) listenerOwner { return listenerUnknown }
