//go:build !linux && !darwin

package agent

import "errors"

func ownHelper() ([]byte, error) {
	return nil, errors.New("apps need the agent to run on Linux or a Mac")
}
