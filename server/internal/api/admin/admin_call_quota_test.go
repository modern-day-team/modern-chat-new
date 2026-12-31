package admin

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type fakeCallQuotaStore struct {
	used      uint32
	videoUsed uint32
	limit     int
	getErr    error
	setErr    error
	resetErr  error
	sets      []int
	resets    int
}

func (f *fakeCallQuotaStore) Limit(userID uint64, period string) (uint32, int, error) {
	if f.getErr != nil {
		return 0, 0, f.getErr
	}
	return f.used, f.limit, nil
}

func (f *fakeCallQuotaStore) GetUsage(userID uint64, period string) (uint32, uint32, error) {
	if f.getErr != nil {
		return 0, 0, f.getErr
	}
	return f.used, f.videoUsed, nil
}

func (f *fakeCallQuotaStore) SetLimit(userID uint64, period string, limitMinutes int) error {
	if f.setErr != nil {
		return f.setErr
	}
	f.limit = limitMinutes
	f.sets = append(f.sets, limitMinutes)
	return nil
}

func (f *fakeCallQuotaStore) Reset(userID uint64, period string) error {
	if f.resetErr != nil {
		return f.resetErr
	}
	f.resets++
	f.used = 0
	return nil
}

var errQuotaStore = errors.New("quota store failure")

func newQuotaTestCtx(method, target, body string, params gin.Params) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, target, nil)
	if body != "" {
		c.Request = httptest.NewRequest(method, target, strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
	}
	c.Params = params
	return c, w
}

func TestCallQuotaReturnsSiteLimitWhenUserHasNoOverride(t *testing.T) {
	h := &AdminHandler{}
	h.SetCallQuotaStore(&fakeCallQuotaStore{used: 60})

	c, w := newQuotaTestCtx(http.MethodGet, "/admin/users/7/call-quota", "", gin.Params{{Key: "id", Value: "7"}})
	h.CallQuota(c)

	if w.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d，body=%s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, `"limitMinutes":300`) {
		t.Fatalf("期望站点默认上限 300，实际 %s", body)
	}
	if !contains(body, `"remainingSeconds":17940`) {
		t.Fatalf("期望剩余秒数 17940，实际 %s", body)
	}
}

func TestCallQuotaUsesUserOverrideLimit(t *testing.T) {
	h := &AdminHandler{}
	h.SetCallQuotaStore(&fakeCallQuotaStore{used: 30, limit: 60})

	c, w := newQuotaTestCtx(http.MethodGet, "/admin/users/7/call-quota", "", gin.Params{{Key: "id", Value: "7"}})
	h.CallQuota(c)

	if w.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d", w.Code)
	}
	if !contains(w.Body.String(), `"limitMinutes":60`) {
		t.Fatalf("期望使用按用户上限 60，实际 %s", w.Body.String())
	}
}

func TestCallQuotaUnlimitedUser(t *testing.T) {
	h := &AdminHandler{}
	h.SetCallQuotaStore(&fakeCallQuotaStore{used: 9000, limit: -1})

	c, w := newQuotaTestCtx(http.MethodGet, "/admin/users/7/call-quota", "", gin.Params{{Key: "id", Value: "7"}})
	h.CallQuota(c)

	if !contains(w.Body.String(), `"unlimited":true`) {
		t.Fatalf("期望 unlimited=true，实际 %s", w.Body.String())
	}
}

func TestCallQuotaRejectsInvalidUserID(t *testing.T) {
	h := &AdminHandler{}
	h.SetCallQuotaStore(&fakeCallQuotaStore{})

	c, w := newQuotaTestCtx(http.MethodGet, "/admin/users/abc/call-quota", "", gin.Params{{Key: "id", Value: "abc"}})
	h.CallQuota(c)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("期望 400，实际 %d", w.Code)
	}
}

func TestSetCallQuotaStoresLimitAndResetsUsage(t *testing.T) {
	store := &fakeCallQuotaStore{used: 120}
	h := &AdminHandler{}
	h.SetCallQuotaStore(store)

	c, w := newQuotaTestCtx(http.MethodPut, "/admin/users/7/call-quota", `{"limitMinutes":90,"reset":true}`, gin.Params{{Key: "id", Value: "7"}})
	h.SetCallQuota(c)

	if w.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d，body=%s", w.Code, w.Body.String())
	}
	if len(store.sets) != 1 || store.sets[0] != 90 {
		t.Fatalf("期望写入上限 90，实际 %v", store.sets)
	}
	if store.resets != 1 {
		t.Fatalf("期望重置一次，实际 %d", store.resets)
	}
}

func TestSetCallQuotaRejectsNegativeLimit(t *testing.T) {
	store := &fakeCallQuotaStore{}
	h := &AdminHandler{}
	h.SetCallQuotaStore(store)

	c, w := newQuotaTestCtx(http.MethodPut, "/admin/users/7/call-quota", `{"limitMinutes":-5}`, gin.Params{{Key: "id", Value: "7"}})
	h.SetCallQuota(c)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("期望 400，实际 %d", w.Code)
	}
	if len(store.sets) != 0 {
		t.Fatalf("非法上限不应写入，实际 %v", store.sets)
	}
}

func TestSetCallQuotaReportsStoreFailure(t *testing.T) {
	h := &AdminHandler{}
	h.SetCallQuotaStore(&fakeCallQuotaStore{setErr: errQuotaStore})

	c, w := newQuotaTestCtx(http.MethodPut, "/admin/users/7/call-quota", `{"limitMinutes":90}`, gin.Params{{Key: "id", Value: "7"}})
	h.SetCallQuota(c)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("期望 500，实际 %d", w.Code)
	}
	if contains(w.Body.String(), errQuotaStore.Error()) {
		t.Fatalf("响应不应回显底层错误，实际 %s", w.Body.String())
	}
}

func TestSetCallQuotaWithoutStoreIsRejected(t *testing.T) {
	h := &AdminHandler{}

	c, w := newQuotaTestCtx(http.MethodPut, "/admin/users/7/call-quota", `{"limitMinutes":90}`, gin.Params{{Key: "id", Value: "7"}})
	h.SetCallQuota(c)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("期望 400，实际 %d", w.Code)
	}
}
