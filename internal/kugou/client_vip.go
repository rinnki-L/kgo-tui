package kugou

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// vipBaseURL 是概念版会员服务地址，与网关不同。变量形式便于 httptest 在包内替换。
var vipBaseURL = "https://kugouvip.kugou.com"

// VIPKind 是概念版会员类型。svip 为主会员，tvip 为副会员（畅听版）；
// 其他 product_type 保留原始串，归为 VIPKindOther。docs/kugou-api.md 的
// 产品取值表仍待固化。
type VIPKind string

const (
	// VIPKindNone 表示没有生效中的会员。
	VIPKindNone VIPKind = ""
	// VIPKindSVIP 是概念版主会员。
	VIPKindSVIP VIPKind = "svip"
	// VIPKindTVIP 是畅听版副会员。
	VIPKindTVIP VIPKind = "tvip"
	// VIPKindOther 是未识别但确实生效的其它会员产品。
	VIPKindOther VIPKind = "other"
)

// VIPMembership 是 busi_vip/busi_vip_list 里的一条产品记录。
// 上游字段随版本漂移，未确认的字段按零值保留，不臆造。
type VIPMembership struct {
	Kind        VIPKind // 由 product_type 归类；未知产品为 VIPKindOther
	ProductType string  // 上游原始 product_type（svip/tvip/...）
	BusiType    string  // 上游 busi_type，概念版通常为 concept
	IsVIP       bool    // is_vip：该产品当前是否生效
	IsPaidVIP   bool    // is_paid_vip：是否付费会员
	// ExpiresAt 是到期时间；上游未给出或格式无法解析时为零值。
	// 日期格式与服务端字段名（vip_end_time/end_time/...）均待实测固化。
	ExpiresAt time.Time
	// ExpiresRaw 保留到期字段原文，供无法解析时显示或排查，不参与判断。
	ExpiresRaw string
}

// VIPStatus 是当前登录账号的会员总览。Memberships 保留全部产品行，
// 顶层字段给出 UI 直接可用的结论。
type VIPStatus struct {
	IsVIP     bool // 任一产品生效即为 true
	IsPaidVIP bool // 任一生效产品为付费会员即为 true
	// Kind 是生效产品里的最高档：svip > tvip > other > none。
	Kind VIPKind
	// ExpiresAt 是最高档生效产品的到期时间；未知时零值。
	ExpiresAt time.Time
	// HasExpiry 区分“到期时间为零值”与“上游未给到期时间”。
	HasExpiry   bool
	Memberships []VIPMembership
}

// UnionVIP 读取当前登录账号的概念版会员状态（GET /v1/get_union_vip）。
// 概念版外层键在 busi_vip 与 busi_vip_list 之间随版本变化，两种都接受：
// 值可以是会员数组、以产品名为键的对象，或单条会员对象。
// 响应 data 为空表示没有会员数据，返回零值 VIPStatus 与 nil error，
// 与未登录（ErrNotLoggedIn）区分。
func (c *Client) UnionVIP(ctx context.Context) (VIPStatus, error) {
	cookie := c.Cookie()
	if strings.TrimSpace(cookie.Token) == "" || strings.TrimSpace(cookie.UserID) == "" || strings.TrimSpace(cookie.UserID) == "0" {
		return VIPStatus{}, fmt.Errorf("读取会员状态需要登录: %w", ErrNotLoggedIn)
	}

	resp, err := c.Do(ctx, &Request{
		Method: http.MethodGet,
		URL:    vipBaseURL + "/v1/get_union_vip",
		Params: Params{
			{Key: "busi_type", Value: "concept"},
		},
		Sign:     SignAndroid,
		ReadOnly: true,
	})
	if err != nil {
		c.clearSessionOnInvalid(resp)
		return VIPStatus{}, err
	}

	var data json.RawMessage
	if err := resp.DecodeData(&data); err != nil {
		if errors.Is(err, ErrNoData) {
			return VIPStatus{}, nil
		}
		return VIPStatus{}, fmt.Errorf("解析会员状态: %w", err)
	}
	status, err := parseUnionVIP(data)
	if err != nil {
		return VIPStatus{}, fmt.Errorf("解析会员状态: %w", err)
	}
	return status, nil
}

// vipWire 是 busi_vip 行的宽松容器：数字/字符串/布尔都先保留原文，
// 再按标量解析，避免上游类型漂移直接导致整段解析失败。
type vipWire struct {
	ProductType      json.RawMessage `json:"product_type"`
	ProductTypeCamel json.RawMessage `json:"productType"`
	BusiType         json.RawMessage `json:"busi_type"`
	BusiTypeCamel    json.RawMessage `json:"busiType"`
	IsVIP            json.RawMessage `json:"is_vip"`
	IsVIPCamel       json.RawMessage `json:"isVIP"`
	IsPaidVIP        json.RawMessage `json:"is_paid_vip"`
	IsPaidVIPCamel   json.RawMessage `json:"isPaidVip"`
	VIPType          json.RawMessage `json:"vip_type"`
	MType            json.RawMessage `json:"m_type"`
	YType            json.RawMessage `json:"y_type"`
	VIPEndTime       json.RawMessage `json:"vip_end_time"`
	VIPEndTimeCamel  json.RawMessage `json:"vipEndTime"`
	SuVIPEndTime     json.RawMessage `json:"su_vip_end_time"`
	EndTime          json.RawMessage `json:"end_time"`
	ExpireTime       json.RawMessage `json:"expire_time"`
	ExpireAt         json.RawMessage `json:"expire_at"`
}

// vipTimeLayouts 是到期时间尝试的格式。服务端实际格式待实测固化，
// 解析失败时 VIPMembership.ExpiresRaw 仍保留原文。
var vipTimeLayouts = []string{
	"2006-01-02 15:04:05",
	"2006-01-02T15:04:05",
	"2006-01-02 15:04",
	"2006-01-02",
	"2006/01/02 15:04:05",
	"2006/01/02",
}

func parseUnionVIP(data json.RawMessage) (VIPStatus, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return VIPStatus{}, nil
	}

	switch trimmed[0] {
	case '{':
		var root map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &root); err != nil {
			return VIPStatus{}, fmt.Errorf("解析 data: %w", err)
		}
		if len(root) == 0 {
			return VIPStatus{}, nil
		}

		var top vipWire
		if err := json.Unmarshal(trimmed, &top); err != nil {
			return VIPStatus{}, fmt.Errorf("解析 data: %w", err)
		}

		rows := make([]VIPMembership, 0, 2)
		for _, key := range []string{"busi_vip", "busi_vip_list"} {
			raw, ok := root[key]
			if !ok {
				continue
			}
			parsed, err := parseVIPRows(raw)
			if err != nil {
				return VIPStatus{}, fmt.Errorf("解析 %s: %w", key, err)
			}
			rows = appendVIPRows(rows, parsed)
		}
		if len(rows) == 0 && looksLikeVIPMembership(root) {
			rows = append(rows, newVIPMembership(top, ""))
		}
		return summarizeVIP(rows, top), nil
	case '[':
		rows, err := parseVIPRows(trimmed)
		if err != nil {
			return VIPStatus{}, err
		}
		return summarizeVIP(rows, vipWire{}), nil
	default:
		return VIPStatus{}, fmt.Errorf("data 既不是对象也不是数组")
	}
}

// parseVIPRows 接受数组、对象映射或单条会员对象。
func parseVIPRows(raw json.RawMessage) ([]VIPMembership, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}

	switch trimmed[0] {
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, fmt.Errorf("解析数组: %w", err)
		}
		rows := make([]VIPMembership, 0, len(items))
		for _, item := range items {
			item = bytes.TrimSpace(item)
			if len(item) == 0 || item[0] != '{' {
				continue
			}
			var w vipWire
			if err := json.Unmarshal(item, &w); err != nil {
				return nil, fmt.Errorf("解析会员行: %w", err)
			}
			rows = append(rows, newVIPMembership(w, ""))
		}
		return rows, nil
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil, fmt.Errorf("解析对象: %w", err)
		}
		if looksLikeVIPMembership(obj) {
			var w vipWire
			if err := json.Unmarshal(trimmed, &w); err != nil {
				return nil, fmt.Errorf("解析会员行: %w", err)
			}
			return []VIPMembership{newVIPMembership(w, "")}, nil
		}
		// 对象映射：键通常是产品名（svip/tvip/...），按字典序保证稳定。
		keys := make([]string, 0, len(obj))
		for key := range obj {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		rows := make([]VIPMembership, 0, len(keys))
		for _, key := range keys {
			itemRaw := bytes.TrimSpace(obj[key])
			if len(itemRaw) == 0 || itemRaw[0] != '{' {
				continue
			}
			var w vipWire
			if err := json.Unmarshal(itemRaw, &w); err != nil {
				return nil, fmt.Errorf("解析会员行 %q: %w", key, err)
			}
			rows = append(rows, newVIPMembership(w, key))
		}
		return rows, nil
	default:
		return nil, nil
	}
}

func looksLikeVIPMembership(obj map[string]json.RawMessage) bool {
	for _, key := range []string{
		"product_type", "productType", "is_vip", "is_paid_vip", "isPaidVip",
		"vip_end_time", "vipEndTime", "su_vip_end_time", "end_time", "expire_time",
	} {
		if _, ok := obj[key]; ok {
			return true
		}
	}
	return false
}

func newVIPMembership(w vipWire, fallbackProduct string) VIPMembership {
	productType := firstNonEmpty(
		vipScalar(w.ProductType),
		vipScalar(w.ProductTypeCamel),
		fallbackProduct,
	)
	expiresRaw := firstNonEmpty(
		vipScalar(w.VIPEndTime),
		vipScalar(w.VIPEndTimeCamel),
		vipScalar(w.SuVIPEndTime),
		vipScalar(w.EndTime),
		vipScalar(w.ExpireTime),
		vipScalar(w.ExpireAt),
	)
	return VIPMembership{
		Kind:        vipKindOf(productType),
		ProductType: productType,
		BusiType:    firstNonEmpty(vipScalar(w.BusiType), vipScalar(w.BusiTypeCamel)),
		IsVIP:       vipScalarBoolAny(w.IsVIP, w.IsVIPCamel),
		IsPaidVIP:   vipScalarBoolAny(w.IsPaidVIP, w.IsPaidVIPCamel),
		ExpiresAt:   parseVIPExpiry(expiresRaw),
		ExpiresRaw:  expiresRaw,
	}
}

// appendVIPRows 合并两个外层键的结果，按 product_type 去重（保留先出现的行），
// 避免同时返回 busi_vip 与 busi_vip_list 的版本重复展示。
func appendVIPRows(dst, src []VIPMembership) []VIPMembership {
	seen := make(map[string]struct{}, len(dst))
	for _, row := range dst {
		if row.ProductType != "" {
			seen[row.ProductType] = struct{}{}
		}
	}
	for _, row := range src {
		if row.ProductType != "" {
			if _, ok := seen[row.ProductType]; ok {
				continue
			}
			seen[row.ProductType] = struct{}{}
		}
		dst = append(dst, row)
	}
	return dst
}

func summarizeVIP(rows []VIPMembership, top vipWire) VIPStatus {
	status := VIPStatus{Memberships: rows}
	for _, row := range rows {
		if !row.IsVIP {
			continue
		}
		status.IsVIP = true
		status.IsPaidVIP = status.IsPaidVIP || row.IsPaidVIP
		if vipKindRank(row.Kind) > vipKindRank(status.Kind) {
			status.Kind = row.Kind
			status.ExpiresAt = row.ExpiresAt
			status.HasExpiry = !row.ExpiresAt.IsZero()
		}
	}
	if status.IsVIP {
		return status
	}

	// 没有产品行时回落到顶层镜像字段（live Lite 同时返回 vip_type/m_type/y_type）。
	// 这些编码的完整含义待验证，只用来判断“是否会员”，不细分类别。
	topIsVIP := vipScalarBoolAny(top.IsVIP, top.IsVIPCamel)
	if !topIsVIP {
		for _, raw := range []json.RawMessage{top.VIPType, top.MType, top.YType} {
			if v := vipScalar(raw); v != "" && v != "0" {
				topIsVIP = true
				break
			}
		}
	}
	if !topIsVIP {
		return status
	}

	status.IsVIP = true
	status.IsPaidVIP = vipScalarBoolAny(top.IsPaidVIP, top.IsPaidVIPCamel)
	productType := firstNonEmpty(vipScalar(top.ProductType), vipScalar(top.ProductTypeCamel))
	status.Kind = vipKindOf(productType)
	if status.Kind == VIPKindNone {
		status.Kind = VIPKindOther
	}
	expiresRaw := firstNonEmpty(
		vipScalar(top.VIPEndTime),
		vipScalar(top.VIPEndTimeCamel),
		vipScalar(top.SuVIPEndTime),
		vipScalar(top.EndTime),
	)
	status.ExpiresAt = parseVIPExpiry(expiresRaw)
	status.HasExpiry = !status.ExpiresAt.IsZero()
	return status
}

func vipKindOf(productType string) VIPKind {
	switch strings.ToLower(strings.TrimSpace(productType)) {
	case "":
		return VIPKindNone
	case "svip":
		return VIPKindSVIP
	case "tvip":
		return VIPKindTVIP
	default:
		return VIPKindOther
	}
}

func vipKindRank(kind VIPKind) int {
	switch kind {
	case VIPKindSVIP:
		return 3
	case VIPKindTVIP:
		return 2
	case VIPKindOther:
		return 1
	default:
		return 0
	}
}

// vipScalar 把数字/字符串/布尔标量统一成文本；缺失/null 返回空串。
func vipScalar(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	return rawString(raw)
}

func vipScalarBool(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return b
	}
	switch strings.ToLower(vipScalar(raw)) {
	case "1", "true", "yes", "y":
		return true
	default:
		return false
	}
}

// vipScalarBoolAny 优先使用 present 的原始字段，缺失时才回落到别名。
func vipScalarBoolAny(primary, fallback json.RawMessage) bool {
	primary = bytes.TrimSpace(primary)
	if len(primary) > 0 && string(primary) != "null" {
		return vipScalarBool(primary)
	}
	return vipScalarBool(fallback)
}

func parseVIPExpiry(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "0000") || strings.HasPrefix(raw, "0001") {
		return time.Time{}
	}
	for _, layout := range vipTimeLayouts {
		if t, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
			return t
		}
	}
	// 秒级时间戳兜底；10 位以上才按时间戳处理，避免把 20261231 当成纪元。
	if len(raw) >= 10 {
		if sec, err := strconv.ParseInt(raw, 10, 64); err == nil && sec > 0 {
			return time.Unix(sec, 0)
		}
	}
	return time.Time{}
}
