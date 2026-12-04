package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
)

// MaxBodyBytes is the contract body limit (64 KB).
const MaxBodyBytes = 64 << 10

// DecodeJSON reads exactly one JSON object, rejects unknown trailing content
// and enforces the 64 KB body limit. Malformed JSON is a 400, not a 422.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any) *Error {
	if r.Body == nil {
		return BadRequest("Body permintaan wajib diisi.")
	}
	if r.ContentLength > MaxBodyBytes {
		return NewError(http.StatusRequestEntityTooLarge, CodeBadRequest, "Ukuran body melebihi 64 KB.")
	}
	ct := r.Header.Get("Content-Type")
	if ct != "" {
		mediaType, _, err := mime.ParseMediaType(ct)
		if err != nil || !strings.EqualFold(mediaType, "application/json") {
			return NewError(http.StatusUnsupportedMediaType, CodeBadRequest, "Content-Type harus application/json.")
		}
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return NewError(http.StatusRequestEntityTooLarge, CodeBadRequest, "Ukuran body melebihi 64 KB.")
		}
		return BadRequest("Body JSON tidak valid.")
	}
	// A second decode must hit EOF; concatenated JSON documents are invalid.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return BadRequest("Body JSON tidak valid.")
	}
	return nil
}

// DecodeOptionalJSON behaves like DecodeJSON but accepts an empty body when
// the request has no content. It is used by endpoints with optional fields.
func DecodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) *Error {
	if r.Body == nil || r.ContentLength == 0 {
		return nil
	}
	return DecodeJSON(w, r, dst)
}

// RequireJSONContentType rejects non-JSON write requests early.
func RequireJSONContentType(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch:
			if r.ContentLength != 0 {
				mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if err != nil || !strings.EqualFold(mediaType, "application/json") {
					WriteError(w, r, NewError(http.StatusUnsupportedMediaType, CodeBadRequest, "Content-Type harus application/json."))
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// MaxBodyMiddleware caps request bodies for handlers that do not use
// DecodeJSON (for example reverse proxies).
func MaxBodyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > MaxBodyBytes {
			WriteError(w, r, NewError(http.StatusRequestEntityTooLarge, CodeBadRequest, "Ukuran body melebihi 64 KB."))
			return
		}
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
		}
		next.ServeHTTP(w, r)
	})
}
