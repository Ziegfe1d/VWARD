//go:build !linux || !vward_doh_lab

package filtercmd

func labDispatch(_ []string) (bool, error) { return false, nil }
