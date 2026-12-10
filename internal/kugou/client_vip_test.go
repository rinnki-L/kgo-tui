package kugou

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// vipServer 把 vipBaseURL 指向本地 httptest，返回 fixture 内容并记录请求。
func vipServer(t *testing.T, fixtureName string) (*httptest.Server, *http.Request) {
	t.Helper()
	got := new(http.Request)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*got = *r.Clone(context.Background())
		_, _ = w.Write(fixture(t, fixtureName))
	}))
	old := vipBaseURL
	vipBaseURL = server.URL
	t.Cleanup(func() {
		vipBaseURL = old
		server.Close()
	})
	return server, got
}

// TestUnionVIPMapsSVIPAndRequest 覆盖 busi_vip 数组、svip 主会员、到期时间与请求参数。
func TestUnionVIPMapsSVIPAndRequest(t *testing.T) {
	_, got := vipServer(t, "vip_svip.json")

	c := testClient(t, "https://gateway.invalid")
	c.SetSession("TOKEN-X", "10001")
	status, err := c.UnionVIP(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !status.IsVIP || !status.IsPaidVIP {
		t.Fatalf("会员标记 = %+v", status)
	}
	if status.Kind != VIPKindSVIP {
		t.Fatalf("Kind = %q，期望 svip", status.Kind)
	}
	if !status.HasExpiry || status.ExpiresAt.Format("2006-01-02 15:04:05") != "2026-12-31 23:59:59" {
		t.Fatalf("到期时间 = %v（HasExpiry=%v）", status.ExpiresAt, status.HasExpiry)
	}
	if len(status.Memberships) != 1 {
		t.Fatalf("Memberships = %+v", status.Memberships)
	}
	row := status.Memberships[0]
	if row.ProductType != "svip" || row.BusiType != "concept" || !row.IsVIP || !row.IsPaidVIP {
		t.Fatalf("会员行 = %+v", row)
	}

	if got.URL.Path != "/v1/get_union_vip" {
		t.Errorf("path = %q", got.URL.Path)
	}
	query := got.URL.Query()
	if query.Get("busi_type") != "concept" {
		t.Errorf("busi_type = %q", query.Get("busi_type"))
	}
	if query.Get("token") != "TOKEN-X" || query.Get("userid") != "10001" {
		t.Errorf("会话参数 = token:%q userid:%q", query.Get("token"), query.Get("userid"))
	}
	if strings.TrimSpace(query.Get("signature")) == "" {
		t.Error("缺少 signature")
	}
}

// TestUnionVIPAcceptsBusiVIPListAndTVIP 覆盖新版外层键 busi_vip_list 与 tvip 副会员。
func TestUnionVIPAcceptsBusiVIPListAndTVIP(t *testing.T) {
	vipServer(t, "vip_busi_vip_list_tvip.json")

	c := testClient(t, "https://gateway.invalid")
	c.SetSession("TOKEN-X", "10002")
	status, err := c.UnionVIP(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !status.IsVIP {
		t.Fatalf("IsVIP = false，status = %+v", status)
	}
	if status.IsPaidVIP {
		t.Fatal("tvip 行 is_paid_vip=0，IsPaidVIP 应为 false")
	}
	if status.Kind != VIPKindTVIP {
		t.Fatalf("Kind = %q，期望 tvip", status.Kind)
	}
	if !status.HasExpiry || status.ExpiresAt.Format("2006-01-02 15:04:05") != "2026-11-30 23:59:59" {
		t.Fatalf("到期时间 = %v", status.ExpiresAt)
	}
}

// TestUnionVIPAcceptsProductMapAndPrefersSVIP 覆盖 busi_vip 对象映射，
// 同时存在 svip/tvip 时总览取主会员。
func TestUnionVIPAcceptsProductMapAndPrefersSVIP(t *testing.T) {
	vipServer(t, "vip_busi_vip_map.json")

	c := testClient(t, "https://gateway.invalid")
	c.SetSession("TOKEN-X", "10003")
	status, err := c.UnionVIP(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Memberships) != 2 {
		t.Fatalf("Memberships = %+v", status.Memberships)
	}
	if status.Kind != VIPKindSVIP {
		t.Fatalf("Kind = %q，期望 svip", status.Kind)
	}
	if status.ExpiresAt.Format("2006-01-02") != "2027-01-15" {
		t.Fatalf("到期时间 = %v，期望取 svip 的 2027-01-15", status.ExpiresAt)
	}
}

// TestUnionVIPEmptyDataReturnsZeroStatus 空 data 是“没有会员数据”，不是错误，
// 必须与未登录分开。
func TestUnionVIPEmptyDataReturnsZeroStatus(t *testing.T) {
	t.Run("data null", func(t *testing.T) {
		vipServer(t, "vip_empty_data.json")
		c := testClient(t, "https://gateway.invalid")
		c.SetSession("TOKEN-X", "10004")
		status, err := c.UnionVIP(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if status.IsVIP || status.IsPaidVIP || status.Kind != VIPKindNone || status.HasExpiry || len(status.Memberships) != 0 {
			t.Fatalf("空 data 状态 = %+v", status)
		}
	})

	t.Run("empty object", func(t *testing.T) {
		old := vipBaseURL
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":{}}`)
		}))
		vipBaseURL = server.URL
		defer func() {
			vipBaseURL = old
			server.Close()
		}()

		c := testClient(t, "https://gateway.invalid")
		c.SetSession("TOKEN-X", "10004")
		status, err := c.UnionVIP(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if status.IsVIP || len(status.Memberships) != 0 {
			t.Fatalf("空对象状态 = %+v", status)
		}
	})
}

func TestUnionVIPRequiresLogin(t *testing.T) {
	c := testClient(t, "https://gateway.invalid")
	if _, err := c.UnionVIP(context.Background()); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("未登录错误 = %v", err)
	}
}

// TestUnionVIPClassifiesNotLoggedIn 上游 20010 与 20018 都应归为未登录；
// 20018 还会清理内存会话。
func TestUnionVIPClassifiesNotLoggedIn(t *testing.T) {
	t.Run("20010", func(t *testing.T) {
		vipServer(t, "error_not_logged_in.json")
		c := testClient(t, "https://gateway.invalid")
		c.SetSession("TOKEN-X", "10005")
		if _, err := c.UnionVIP(context.Background()); !errors.Is(err, ErrNotLoggedIn) {
			t.Fatalf("错误 = %v，期望 ErrNotLoggedIn", err)
		}
	})

	t.Run("20018 clears session", func(t *testing.T) {
		old := vipBaseURL
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"status":0,"error_code":20018,"msg":"登录失效"}`)
		}))
		vipBaseURL = server.URL
		defer func() {
			vipBaseURL = old
			server.Close()
		}()

		c := testClient(t, "https://gateway.invalid")
		c.SetSession("TOKEN-X", "10005")
		if _, err := c.UnionVIP(context.Background()); !errors.Is(err, ErrNotLoggedIn) {
			t.Fatalf("错误 = %v，期望 ErrNotLoggedIn", err)
		}
		if c.Cookie().Token != "" || c.Cookie().UserID != "" {
			t.Fatalf("20018 后内存会话 = %+v", c.Cookie())
		}
	})
}
