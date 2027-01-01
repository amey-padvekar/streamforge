//go:build !windows && !(darwin && cgo)

package input

import "errors"

func newInjector() (injector, error) {
	return nil, errors.New("input control needs Windows, or macOS built with cgo")
}
