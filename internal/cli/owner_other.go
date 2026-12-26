//go:build !unix

package cli

func becomeOwner(string) error { return nil }
