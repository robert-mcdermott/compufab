//go:build !linux && !darwin

package agent

import "errors"

func freeDisk(string) (int64, error) { return 0, errors.ErrUnsupported }
