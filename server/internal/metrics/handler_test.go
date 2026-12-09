package metrics

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestHandlerTokenPolicy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name       string
		token      string
		allowEmpty bool
		auth       string
		want       int
	}{
		{name: "production without token is closed", want: http.StatusUnauthorized},
		{name: "development without token is open", allowEmpty: true, want: http.StatusOK},
		{name: "configured token requires bearer", token: "secret", want: http.StatusUnauthorized},
		{name: "configured token accepts bearer", token: "secret", auth: "Bearer secret", want: http.StatusOK},
		{name: "wrong bearer rejected", token: "secret", auth: "Bearer wrong", want: http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/metrics", nil)
			if tc.auth != "" {
				c.Request.Header.Set("Authorization", tc.auth)
			}
			Handler(tc.token, tc.allowEmpty)(c)
			if w.Code != tc.want {
				t.Fatalf("want %d, got %d", tc.want, w.Code)
			}
		})
	}
}
