package main

import (
	"errors"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"regexp"
)

const stockFilterComponentMarker = "/opt/etc/vward/components/ads-privacy-guard.disabled"

var legacyBootstrapMarker = regexp.MustCompile(`^disabled by install[.]sh [0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}[+-][0-9]{4}: (legacy )?AdGuard Home not found\n$`)

// Only exact, locally owned installer markers refer exclusively to the old
// AGH worker. Any explicit or unverified component disable stops filtering,
// never DNS resolution or the protected route dispatch. No marker is changed.
func nativeComponentAllowed(path string) bool {
	if path == "" {
		return true
	}
	fd, e := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(e, unix.ENOENT) {
		return true
	}
	if e != nil {
		return false
	}
	f := os.NewFile(uintptr(fd), "component marker")
	defer f.Close()
	var st, after unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&0022 != 0 || st.Nlink != 1 || st.Uid != uint32(os.Geteuid()) || st.Size < 1 || st.Size > 128 {
		return false
	}
	b, e := io.ReadAll(io.LimitReader(f, 129))
	return e == nil && int64(len(b)) == st.Size && unix.Fstat(fd, &after) == nil && st.Size == after.Size && st.Ctim == after.Ctim && st.Mtim == after.Mtim && legacyBootstrapMarker.Match(b)
}
func nativeMarkerForStore(store string) string {
	if store == frontFilterStore {
		return stockFilterComponentMarker
	}
	return ""
}
