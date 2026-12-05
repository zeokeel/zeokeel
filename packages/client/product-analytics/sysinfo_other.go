//go:build !linux && !darwin && !windows

// Go-only: platforms without total-memory or CPU probes report them unavailable.

package productanalytics

import "errors"

func totalMemory() (uint64, error) { return 0, errors.New("unsupported") }

func cpuModels() ([]string, error) { return nil, errors.New("unsupported") }
