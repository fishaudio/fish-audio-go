package fishaudio

import (
	"bytes"
	"io"
	"net/http"
)

// AudioStream wraps an HTTP response for streaming audio data.
//
// It provides two ways to consume audio:
//   - Iterate chunk-by-chunk using Next() and Bytes()
//   - Collect all chunks at once using Collect()
//
// A stream is read by one goroutine at a time.
//
// Example:
//
//	stream, err := client.TTS.Stream(ctx, params)
//	if err != nil {
//	    return err
//	}
//	defer stream.Close()
//	for stream.Next() {
//	    chunk := stream.Bytes()
//	    fmt.Println(len(chunk), "bytes") // process chunk
//	}
//	if err := stream.Err(); err != nil {
//	    return err
//	}
//
// Or collect all at once:
//
//	stream, err := client.TTS.Stream(ctx, params)
//	if err != nil {
//	    return err
//	}
//	audio, err := stream.Collect()
//	if err != nil {
//	    return err
//	}
//	fmt.Println(len(audio), "bytes")
type AudioStream struct {
	// Header holds the headers of the HTTP response that opened the stream,
	// for example x-fish-trace-id. It stays readable after the stream is
	// closed or has failed.
	Header http.Header `json:"-"`

	resp      *http.Response
	buf       []byte
	chunkSize int
	err       error
	eof       bool
	closed    bool
}

// newAudioStream creates a new AudioStream from an HTTP response.
func newAudioStream(resp *http.Response) *AudioStream {
	return &AudioStream{
		Header:    resp.Header,
		resp:      resp,
		chunkSize: 4096,
	}
}

// Next advances to the next chunk of audio data.
// A read can provide a final chunk and a terminal error together. Check Err after iteration.
func (s *AudioStream) Next() bool {
	if s.closed || s.eof || s.err != nil {
		return false
	}

	s.buf = make([]byte, s.chunkSize)
	n, err := s.resp.Body.Read(s.buf)
	if err == io.EOF {
		s.eof = true
	} else if err != nil {
		s.err = err
	}

	s.buf = s.buf[:n]
	return n > 0 || err == nil
}

// Bytes returns the current chunk of audio data.
// Only valid after a successful call to Next().
func (s *AudioStream) Bytes() []byte {
	return s.buf
}

// Err returns any error that occurred during iteration.
func (s *AudioStream) Err() error {
	return s.err
}

// Collect reads all remaining audio data and returns it as a single byte slice.
// This consumes the stream and closes it automatically.
func (s *AudioStream) Collect() ([]byte, error) {
	defer func() { _ = s.Close() }()

	var buf bytes.Buffer
	_, err := io.Copy(&buf, s.resp.Body)
	if err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

// Close closes the underlying response body. Close a stream you stop
// reading: an abandoned stream stays open until it is closed or its context
// ends.
func (s *AudioStream) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	if s.resp != nil && s.resp.Body != nil {
		return s.resp.Body.Close()
	}
	return nil
}

// Read implements io.Reader interface.
func (s *AudioStream) Read(p []byte) (n int, err error) {
	if s.closed || s.eof {
		return 0, io.EOF
	}
	return s.resp.Body.Read(p)
}
