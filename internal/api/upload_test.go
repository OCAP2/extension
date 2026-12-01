package api

import (
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/OCAP2/extension/v5/pkg/core"
	"github.com/stretchr/testify/require"
)

func TestUploadEarlyRejection(t *testing.T) {
	server := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	client := server.Client()
	c := New(server.URL, "synthetic")
	c.httpClient.Transport = client.Transport
	recording := filepath.Join(t.TempDir(), "synthetic.json.gz")
	require.NoError(t, os.WriteFile(recording, make([]byte, 1024*1024), 0o600))
	err := c.Upload(recording, core.UploadMetadata{})
	require.ErrorContains(t, err, "upload returned status 401")
	require.NoError(t, os.Remove(recording), "the upload releases the file on return")
}

type rejectMultipartWrite struct {
	substring string
	err       error
}

func (w rejectMultipartWrite) Write(data []byte) (int, error) {
	if strings.Contains(string(data), w.substring) {
		return 0, w.err
	}
	return len(data), nil
}

func TestWriteUploadReportsMultipartFailures(t *testing.T) {
	want := errors.New("synthetic write failure")
	for _, tc := range []struct {
		name, reject, detail string
	}{
		{"field", `name="secret"`, "write form field secret"},
		{"file header", `name="file"`, "create form file"},
		{"final boundary", "--synthetic-boundary--", "complete form"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writer := multipart.NewWriter(rejectMultipartWrite{substring: tc.reject, err: want})
			require.NoError(t, writer.SetBoundary("synthetic-boundary"))
			err := writeUpload(writer, strings.NewReader("mission"), "synthetic.json.gz", "synthetic", core.UploadMetadata{})
			require.ErrorIs(t, err, want)
			require.ErrorContains(t, err, tc.detail)
		})
	}
	writer := multipart.NewWriter(io.Discard)
	require.ErrorIs(t, writeUpload(writer, iotest.ErrReader(want), "synthetic.json.gz", "synthetic", core.UploadMetadata{}), want)
}
