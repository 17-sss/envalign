//go:build !unix

package cli

import "errors"

func isHardLinkUnsupported(err error) bool {
	return errors.Is(err, errors.ErrUnsupported)
}
