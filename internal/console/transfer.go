package console

import (
	"io"
	"net/http"

	"vward/internal/configtransfer"
)

const (
	exportPath       = "/api/v1/config/export"
	previewPath      = "/api/v1/config/preview"
	maxTransferBytes = 4 * 1024
)

// readPreviewBody reads at most 4 KiB plus one sentinel byte. It is an
// in-memory recorder helper, not a network timeout or real upload mechanism.
// Cancellation is checked between synchronous reads; no worker is created.
func readPreviewBody(r *http.Request) ([]byte, int) {
	if r.Context().Err() != nil {
		return nil, http.StatusRequestTimeout
	}
	if r.ContentLength > maxTransferBytes {
		return nil, http.StatusRequestEntityTooLarge
	}
	if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 || r.ContentLength < -1 {
		return nil, http.StatusBadRequest
	}

	var buf [maxTransferBytes + 1]byte
	n := 0
	for n < len(buf) {
		if r.Context().Err() != nil {
			return nil, http.StatusRequestTimeout
		}
		k, err := r.Body.Read(buf[n:])
		if r.Context().Err() != nil {
			return nil, http.StatusRequestTimeout
		}
		if k < 0 || k > len(buf)-n {
			return nil, http.StatusBadRequest
		}
		n += k
		if n > maxTransferBytes {
			return nil, http.StatusRequestEntityTooLarge
		}
		if err == io.EOF {
			break
		}
		// A non-progressing synthetic reader must not cause an endless loop.
		if err != nil || k == 0 {
			return nil, http.StatusBadRequest
		}
	}
	if n == 0 || r.ContentLength >= 0 && int64(n) != r.ContentLength {
		return nil, http.StatusBadRequest
	}
	return buf[:n], 0
}

// serveTransferPreview is called only after the common synthetic access,
// exact path, method and query checks. The current fixture is immutable and
// the candidate is never stored, applied, or passed to a runtime adapter.
func (h *syntheticHandler) serveTransferPreview(w http.ResponseWriter, r *http.Request) {
	if r.Context().Err() != nil {
		hold(w, http.StatusRequestTimeout)
		return
	}
	types := r.Header.Values("Content-Type")
	if len(types) != 1 || types[0] != "application/json" || len(r.Header.Values("Content-Encoding")) != 0 {
		hold(w, http.StatusUnsupportedMediaType)
		return
	}
	body, status := readPreviewBody(r)
	if status != 0 {
		hold(w, status)
		return
	}
	candidate, err := configtransfer.Decode(body)
	if r.Context().Err() != nil {
		hold(w, http.StatusRequestTimeout)
		return
	}
	if err != nil {
		hold(w, http.StatusBadRequest)
		return
	}
	preview, err := configtransfer.Preview(h.current, candidate)
	if err != nil {
		hold(w, http.StatusConflict)
		return
	}
	out, err := preview.JSON()
	if err != nil || len(out) > maxTransferBytes {
		hold(w, http.StatusInternalServerError)
		return
	}
	if r.Context().Err() != nil {
		hold(w, http.StatusRequestTimeout)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(out)
}
