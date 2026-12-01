package responses

import (
	"bytes"
	"net/http"
)

func NewRecorder() *Recorder {
	return &Recorder{
		Buf: bytes.NewBuffer([]byte{}),
		staged: http.Response{
			Header:     make(http.Header),
			StatusCode: http.StatusBadGateway, // Default to 502 Bad Gateway for early-fire in error cases
		},
	}
}

type Recorder struct {
	staged http.Response

	Buf *bytes.Buffer
}

func (o *Recorder) Status() int {
	return o.staged.StatusCode
}

func (o *Recorder) Reset() {
	o.staged = http.Response{
		Header: make(http.Header)}
	o.Buf.Reset()
}

func (o *Recorder) Header() http.Header {
	return o.staged.Header
}

func (o *Recorder) Write(bytes []byte) (int, error) {
	return o.Buf.Write(bytes)
}

func (o *Recorder) WriteHeader(statusCode int) {
	o.staged.StatusCode = statusCode
}
