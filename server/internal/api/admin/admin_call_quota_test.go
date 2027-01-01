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

// 管理员 / 站长不限通话时长：后台弹窗必须显示「无限制」，而不是把站点默认额度
// （语音 300 分钟 + 视频 60 分钟）算成「剩余 6 小时」。同时验证按用户配置的上限
// 不会覆盖豁免身份。
func TestQuotaViewExemptAdminIsUnlimited(t *testing.T) {
	h := &AdminHandler{}
	// 带一个按用户配置的上限 60：豁免用户仍应为不限
	v := h.quotaView(1, true, 3600, 1800, 60)

	if !v.TotalUnlimited || !v.Voice.Unlimited || !v.Video.Unlimited {
		t.Fatalf("管理员/站长应为全部不限，实际 %+v", v)
	}
	if v.Voice.RemainingSeconds != 0 || v.Video.RemainingSeconds != 0 || v.RemainingTotalSeconds != 0 {
		t.Fatalf("不限时剩余秒数应为 0，实际 %+v", v)
	}
	if !v.Unlimited {
		t.Fatalf("兼容字段 unlimited 应为 true，实际 %+v", v)
	}
	// 已用时长仍如实回显（仅用于展示，不参与剩余计算）
	if v.Voice.UsedSeconds != 3600 || v.Video.UsedSeconds != 1800 {
		t.Fatalf("已用时长应保留，实际 %+v", v)
	}
}

// 普通用户仍按站点默认额度计算剩余（防止豁免逻辑误伤普通用户）。
func TestQuotaViewRegularUserKeepsSiteLimit(t *testing.T) {
	h := &AdminHandler{}
	v := h.quotaView(9, false, 60, 30, 0)

	if v.TotalUnlimited || v.Voice.Unlimited || v.Video.Unlimited {
		t.Fatalf("普通用户不应被标记为不限，实际 %+v", v)
	}
	if v.Voice.LimitMinutes != 300 || v.Video.LimitMinutes != 60 {
		t.Fatalf("应按站点默认额度 300/60，实际 %+v", v)
	}
	if v.RemainingTotalSeconds != 300*60-60+60*60-30 {
		t.Fatalf("剩余合计应为两维度之和，实际 %d", v.RemainingTotalSeconds)
	}
}
