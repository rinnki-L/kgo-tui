package kugou

import "testing"

// golden 值由独立脚本（Python hashlib）按上游拼接规则算出，不依赖实现本身。
func TestSignatureAndroidGolden(t *testing.T) {
	params := Params{
		{Key: "a", Value: 1},
		{Key: "b", Value: 2},
		{Key: "z", Value: Object{
			{Key: "x", Value: "y"},
			{Key: "n", Value: 3},
		}},
	}
	got := SignatureAndroid(params, []byte(`{"q":1}`), "testsalt")
	want := "6e1b3cb6d03cbd108cd8e62c918a68fd"
	t.Logf("android body 签名 = %s", got)
	if got != want {
		t.Fatalf("android 签名 = %s，期望 %s", got, want)
	}

	get := Params{{Key: "a", Value: 1}, {Key: "z", Value: 2}}
	if got, want := SignatureAndroid(get, nil, "testsalt"), "850764070a255ca15c02140f3baaebb6"; got != want {
		t.Logf("android GET 签名 = %s", got)
		t.Fatalf("android GET 签名 = %s，期望 %s", got, want)
	}
}

func TestSignatureWebGolden(t *testing.T) {
	params := Params{
		{Key: "keyword", Value: "周杰伦"},
		{Key: "platform", Value: "AndroidFilter"},
		{Key: "page", Value: 1},
	}
	got := SignatureWeb(params, []byte(`{"body":true}`), "websalt")
	want := "b8a04ee6453cd8497777b2bf21752781"
	t.Logf("web 签名 = %s", got)
	if got != want {
		t.Fatalf("web 签名 = %s，期望 %s", got, want)
	}
}

// 用内嵌默认盐断言确定性；期望值由独立脚本（Python hashlib）按上游拼接规则算出。
func TestDefaultSaltsGolden(t *testing.T) {
	androidParams := Params{
		{Key: "a", Value: 1},
		{Key: "b", Value: 2},
		{Key: "z", Value: Object{
			{Key: "x", Value: "y"},
			{Key: "n", Value: 3},
		}},
	}
	if got, want := SignatureAndroid(androidParams, []byte(`{"q":1}`), DefaultSignSalt), "23cca15a81d5bdfc3a9a34032ba7219d"; got != want {
		t.Fatalf("默认 android 签名 = %s，期望 %s", got, want)
	}
	get := Params{{Key: "a", Value: 1}, {Key: "z", Value: 2}}
	if got, want := SignatureAndroid(get, nil, DefaultSignSalt), "bc96183034499bfec1bda10e93b2c01e"; got != want {
		t.Fatalf("默认 android GET 签名 = %s，期望 %s", got, want)
	}

	webParams := Params{
		{Key: "keyword", Value: "周杰伦"},
		{Key: "platform", Value: "AndroidFilter"},
		{Key: "page", Value: 1},
	}
	if got, want := SignatureWeb(webParams, []byte(`{"body":true}`), DefaultWebSalt), "75d4c5cd09870e4b5e6549ebfac39c1a"; got != want {
		t.Fatalf("默认 web 签名 = %s，期望 %s", got, want)
	}

	if got, want := SignKey("ABC", DefaultSignKeySalt, "3116", "mid123", "42"), "b3547f7c1c35807736e199229589865f"; got != want {
		t.Fatalf("默认 signKey = %s，期望 %s", got, want)
	}
	if got, want := SignKey("ABC", DefaultSignKeySalt, "3116", "mid123", ""), "0cea93a53980ea16b4226c6473ec5e46"; got != want {
		t.Fatalf("默认 signKey（空 userid） = %s，期望 %s", got, want)
	}

	// 同一输入多次签名必须一致，不依赖随机或调用次序。
	for i := 0; i < 5; i++ {
		if got := SignatureAndroid(androidParams, []byte(`{"q":1}`), DefaultSignSalt); got != "23cca15a81d5bdfc3a9a34032ba7219d" {
			t.Fatalf("默认 android 签名不确定: %s", got)
		}
	}
}

func TestSignatureRegisterGolden(t *testing.T) {
	params := Params{{Key: "part", Value: 1}, {Key: "platid", Value: 2}}
	got := SignatureRegister(params, "1014")
	want := "3be0f2ebde7da28161927749ab76ba88"
	t.Logf("register 签名 = %s", got)
	if got != want {
		t.Fatalf("register 签名 = %s，期望 %s", got, want)
	}
}

func TestSignKeyGolden(t *testing.T) {
	got := SignKey("ABC", "keysalt", "3116", "mid123", "42")
	want := "d7be38fec68dfa2c0c19aea0f046e34d"
	t.Logf("signKey = %s", got)
	if got != want {
		t.Fatalf("signKey = %s，期望 %s", got, want)
	}
	if got := SignKey("ABC", "keysalt", "3116", "mid123", ""); got == "" {
		t.Fatal("空 userid 应回退为 0")
	}
}

func TestSignatureObjectKeyOrderMatters(t *testing.T) {
	ordered := Params{{Key: "z", Value: Object{{Key: "a", Value: 1}, {Key: "b", Value: 2}}}}
	reordered := Params{{Key: "z", Value: Object{{Key: "b", Value: 2}, {Key: "a", Value: 1}}}}
	if SignatureAndroid(ordered, nil, "s") == SignatureAndroid(reordered, nil, "s") {
		t.Fatal("JSON body 键序不同，android 签名应不同")
	}
	for i := 0; i < 5; i++ {
		if got := SignatureAndroid(ordered, nil, "s"); got != SignatureAndroid(ordered, nil, "s") {
			t.Fatal("同一输入的签名必须确定")
		}
	}
}
