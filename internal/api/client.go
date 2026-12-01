// internal/api/client.go
package api

import (
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/OCAP2/extension/v5/pkg/core"
)

// PathPrefix is the API path prefix appended to the base server URL.
const PathPrefix = "/api"

// DefaultUploadTimeout is the default upload timeout when the caller
// does not provide one. It covers the full request (including body
// streaming), so it must be generous enough for tens-of-MB uploads
// across a slow reverse proxy.
const DefaultUploadTimeout = 10 * time.Minute

// ClientConfig configures the API client. All fields are optional —
// zero values resolve to sensible defaults.
type ClientConfig struct {
	// UploadTimeout is the maximum duration for the total upload request
	// (including streaming the body). Defaults to DefaultUploadTimeout.
	UploadTimeout time.Duration
}

// Client handles communication with the OCAP web frontend.
type Client struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
}

// New creates a new API client with default configuration.
func New(baseURL, apiKey string) *Client {
	return NewWithConfig(baseURL, apiKey, ClientConfig{})
}

// NewWithConfig creates a new API client with custom configuration.
func NewWithConfig(baseURL, apiKey string, cfg ClientConfig) *Client {
	timeout := cfg.UploadTimeout
	if timeout <= 0 {
		timeout = DefaultUploadTimeout
	}
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/") + PathPrefix,
		apiKey:     apiKey,
		httpClient: &http.Client{Timeout: timeout},
	}
}

// Healthcheck checks if the OCAP web frontend is reachable.
func (c *Client) Healthcheck() error {
	resp, err := c.httpClient.Get(c.baseURL + "/healthcheck")
	if err != nil {
		return fmt.Errorf("healthcheck request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck returned status %d", resp.StatusCode)
	}
	return nil
}

// Upload sends a gzipped JSON mission file to the OCAP web frontend.
func (c *Client) Upload(filePath string, meta core.UploadMetadata) error {
	file, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("failed to open file: %w", err)
	}
	defer func() { _ = file.Close() }()

	pr, pw := io.Pipe()
	writer := multipart.NewWriter(pw)
	req, err := http.NewRequest(http.MethodPost, c.baseURL+"/v1/operations/add", pr)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())

	var writeErr error
	written := make(chan struct{})
	go func() {
		defer close(written)
		writeErr = writeUpload(writer, file, filepath.Base(filePath), c.apiKey, meta)
		_ = pw.CloseWithError(writeErr)
	}()
	defer func() {
		_ = pr.Close()
		<-written
	}()

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("upload request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		// A server can reject the upload before it consumes the request body.
		_ = pr.Close()
		return fmt.Errorf("upload returned status %d", resp.StatusCode)
	}
	<-written
	return writeErr
}

func writeUpload(writer *multipart.Writer, file io.Reader, filename, secret string, meta core.UploadMetadata) error {
	fields := [][2]string{
		{"secret", secret},
		{"filename", filename},
		{"worldName", meta.WorldName},
		{"missionName", meta.MissionName},
		{"missionDuration", fmt.Sprintf("%f", meta.MissionDuration)},
		{"tag", meta.Tag},
	}
	if len(meta.FocusRanges) > 0 {
		first := meta.FocusRanges[0]
		fields = append(fields,
			[2]string{"focusStart", strconv.FormatUint(uint64(first.Start), 10)},
			[2]string{"focusEnd", strconv.FormatUint(uint64(first.End), 10)},
		)
	}
	for _, field := range fields {
		if err := writer.WriteField(field[0], field[1]); err != nil {
			return fmt.Errorf("failed to write form field %s: %w", field[0], err)
		}
	}

	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		return fmt.Errorf("failed to create form file: %w", err)
	}
	if _, err := io.Copy(part, file); err != nil {
		return fmt.Errorf("failed to copy file: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("failed to complete form: %w", err)
	}
	return nil
}
