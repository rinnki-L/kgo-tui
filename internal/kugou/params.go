package kugou

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
)

// Param 是一个有序键值对。请求参数和 JSON 对象都用它表示：
// 酷狗签名要求 JSON 键序稳定，不能直接用 Go 的 map 序列化。
type Param struct {
	Key   string
	Value any
}

// Params 是保持传入顺序的参数集合。android/web/register 签名会各自排序，
// 但请求体的 JSON 序列化与调用方写入顺序一致。
type Params []Param

// Object 是签名中需要 JSON.stringify 的对象值，序列化时保持键序。
// 它实现 json.Marshaler，嵌套在 Params 里也能得到稳定 JSON。
type Object []Param

// MarshalJSON 按声明顺序输出对象，并关闭 HTML 转义（与 JS JSON.stringify 一致）。
func (o Object) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, p := range o {
		if i > 0 {
			buf.WriteByte(',')
		}
		key, err := marshalJSONString(p.Key)
		if err != nil {
			return nil, err
		}
		buf.Write(key)
		buf.WriteByte(':')
		val, err := marshalJSONValue(p.Value)
		if err != nil {
			return nil, err
		}
		buf.Write(val)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// Get 返回键对应的值。
func (p Params) Get(key string) (any, bool) {
	for _, kv := range p {
		if kv.Key == key {
			return kv.Value, true
		}
	}
	return nil, false
}

// GetString 返回字符串值；缺失或类型不符时返回空串。
func (p Params) GetString(key string) string {
	v, ok := p.Get(key)
	if !ok {
		return ""
	}
	return valueString(v)
}

// Set 追加或替换一个键，返回新集合（不修改原切片）。
func (p Params) Set(key string, value any) Params {
	out := p.Clone()
	for i := range out {
		if out[i].Key == key {
			out[i].Value = value
			return out
		}
	}
	return append(out, Param{Key: key, Value: value})
}

// Clone 复制一份参数，避免请求之间共享底层数组。
func (p Params) Clone() Params {
	if p == nil {
		return nil
	}
	out := make(Params, len(p))
	copy(out, p)
	return out
}

// MergeParams 用 overlay 覆盖 base，overlay 的顺序优先，且不修改入参。
func MergeParams(base, overlay Params) Params {
	out := base.Clone()
	for _, kv := range overlay {
		out = out.Set(kv.Key, kv.Value)
	}
	return out
}

// QueryValues 转成 net/url 查询串；对象值按 JSON 序列化。
func (p Params) QueryValues() url.Values {
	values := make(url.Values, len(p))
	for _, kv := range p {
		values.Set(kv.Key, valueString(kv.Value))
	}
	return values
}

// SortedKeys 返回按 key 升序排列的键，供签名使用。
func (p Params) SortedKeys() []string {
	keys := make([]string, 0, len(p))
	for _, kv := range p {
		keys = append(keys, kv.Key)
	}
	sort.Strings(keys)
	return keys
}

// valueString 模拟 JS 模板字符串的取值：对象走 JSON.stringify，其余按字面量。
func valueString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case int:
		return strconv.Itoa(x)
	case int32:
		return strconv.FormatInt(int64(x), 10)
	case int64:
		return strconv.FormatInt(x, 10)
	case uint:
		return strconv.FormatUint(uint64(x), 10)
	case uint32:
		return strconv.FormatUint(uint64(x), 10)
	case uint64:
		return strconv.FormatUint(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	case Object:
		return marshalToString(x)
	case *Object:
		return marshalToString(*x)
	case json.RawMessage:
		return string(x)
	default:
		// 其它对象（含切片）按 JSON 输出，与上游 JSON.stringify 的意图一致。
		return marshalToString(v)
	}
}

func marshalToString(v any) string {
	data, err := marshalJSONValue(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(data)
}

func marshalJSONValue(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func marshalJSONString(s string) ([]byte, error) {
	return marshalJSONValue(s)
}
