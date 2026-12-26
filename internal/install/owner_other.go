//go:build !unix

package install

func othersMayRead() {}

func ofSomeoneElse(string) bool { return false }
