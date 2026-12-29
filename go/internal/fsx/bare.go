package fsx

import (
	"errors"
	"os"
)

// Bare is err without the operation and the path it names.
func Bare(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}
