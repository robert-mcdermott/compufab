//go:build !linux && !darwin

package disk

import "errors"

func Free(string) (int64, error) { return 0, errors.ErrUnsupported }
