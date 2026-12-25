package serv

import (
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v3"
)

type timedOutResponseWriter struct{ *httptest.ResponseRecorder }

func (timedOutResponseWriter) Write([]byte) (int, error) { return 0, os.ErrDeadlineExceeded }

func TestResponseHandlerWriteTimeout(t *testing.T) {
	w := timedOutResponseWriter{httptest.NewRecorder()}
	req := httptest.NewRequest("POST", "/api/v1/graphql", nil)
	svc := &graphjinService{}
	svc.responseHandler(req.Context(), w, req, time.Now(), core.RequestConfig{}, &core.Result{}, nil)
}
