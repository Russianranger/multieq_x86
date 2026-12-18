//go:build !windows

package msvc

import (
	"context"
	"errors"
)

func msiexecAdmin(context.Context, string, string) error {
	return errors.New("the Windows SDK can only be unpacked on Windows")
}
