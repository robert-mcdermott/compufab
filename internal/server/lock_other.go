//go:build !unix

package server

func lockDir(string) (unlock func(), err error) { return func() {}, nil }
