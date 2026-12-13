package config

import (
	"reflect"
	"testing"
)

func TestKeys(t *testing.T) {
	want := []string{
		"region",
		"max_hourly",
		"name",
		"listen_host",
		"listen_port",
		"ssh_user",
		"ssh_port",
		"ttl",
		"bandwidth_mbps",
		"output",
		"color",
	}
	if got := Keys(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Keys() = %v，期望 %v", got, want)
	}
}

func TestKeysReturnsCopy(t *testing.T) {
	keys := Keys()
	keys[0] = "tampered"
	if Keys()[0] != "region" {
		t.Fatal("Keys 返回值被修改后影响了内部状态")
	}
}

func TestSetAndGetEachKey(t *testing.T) {
	cases := []struct {
		key     string
		value   string
		wantGet string
		check   func(Config) bool
	}{
		{"region", "ap-shanghai", "ap-shanghai", func(cfg Config) bool { return cfg.Region == "ap-shanghai" }},
		{"max_hourly", "0.085", "0.085", func(cfg Config) bool { return cfg.MaxHourly == 0.085 }},
		{"max_hourly", "1", "1", func(cfg Config) bool { return cfg.MaxHourly == 1 }},
		{"name", "lab", "lab", func(cfg Config) bool { return cfg.Name == "lab" }},
		{"listen_host", "127.0.0.1", "127.0.0.1", func(cfg Config) bool { return cfg.ListenHost == "127.0.0.1" }},
		{"listen_port", "2080", "2080", func(cfg Config) bool { return cfg.ListenPort == 2080 }},
		{"ssh_user", "root", "root", func(cfg Config) bool { return cfg.SSHUser == "root" }},
		{"ssh_port", "2200", "2200", func(cfg Config) bool { return cfg.SSHPort == 2200 }},
		{"ttl", "90m", "90m", func(cfg Config) bool { return cfg.TTL == "90m" }},
		{"bandwidth_mbps", "50", "50", func(cfg Config) bool { return cfg.Bandwidth == 50 }},
		{"output", "text", "text", func(cfg Config) bool { return cfg.Output == "text" }},
		{"color", "never", "never", func(cfg Config) bool { return cfg.Color == "never" }},
	}
	for _, testCase := range cases {
		t.Run(testCase.key+"="+testCase.value, func(t *testing.T) {
			cfg := Default()
			if err := Set(&cfg, testCase.key, testCase.value); err != nil {
				t.Fatalf("Set 出错：%v", err)
			}
			if !testCase.check(cfg) {
				t.Fatalf("字段未更新：%+v", cfg)
			}
			got, err := Get(cfg, testCase.key)
			if err != nil {
				t.Fatalf("Get 出错：%v", err)
			}
			if got != testCase.wantGet {
				t.Fatalf("Get = %q，期望 %q", got, testCase.wantGet)
			}
		})
	}
}

func TestGetFloatTrimsZeros(t *testing.T) {
	cfg := Default()
	cfg.MaxHourly = 0.10
	got, err := Get(cfg, "max_hourly")
	if err != nil {
		t.Fatalf("Get 出错：%v", err)
	}
	if got != "0.1" {
		t.Fatalf("浮点显示 = %q，期望 0.1", got)
	}
	cfg.MaxHourly = 0
	if got, _ := Get(cfg, "max_hourly"); got != "0" {
		t.Fatalf("零值显示 = %q，期望 0", got)
	}
}

func TestSetClearsOptionalFields(t *testing.T) {
	cfg := Default()
	cfg.Region = "ap-guangzhou"
	cfg.TTL = "2h"
	for _, key := range []string{"region", "name", "ttl"} {
		if err := Set(&cfg, key, ""); err != nil {
			t.Fatalf("清空 %s 出错：%v", key, err)
		}
	}
	if cfg.Region != "" || cfg.Name != "" || cfg.TTL != "" {
		t.Fatalf("字段未清空：%+v", cfg)
	}
}

func TestSetRejectsInvalidValues(t *testing.T) {
	cases := []struct {
		key   string
		value string
	}{
		{"max_hourly", "abc"},
		{"max_hourly", "-1"},
		{"max_hourly", "NaN"},
		{"max_hourly", "Inf"},
		{"listen_port", "abc"},
		{"listen_port", "0"},
		{"listen_port", "65536"},
		{"ssh_port", "-1"},
		{"listen_host", ""},
		{"listen_host", "0.0.0.0"},
		{"ssh_user", "  "},
		{"ttl", "tomorrow"},
		{"ttl", "0s"},
		{"ttl", "-1h"},
		{"bandwidth_mbps", "abc"},
		{"bandwidth_mbps", "-1"},
		{"bandwidth_mbps", "201"},
		{"output", "xml"},
		{"output", "JSON"},
		{"color", "sometimes"},
	}
	for _, testCase := range cases {
		t.Run(testCase.key+"="+testCase.value, func(t *testing.T) {
			cfg := Default()
			before := cfg
			err := Set(&cfg, testCase.key, testCase.value)
			requireCode(t, err, "CONFIG_VALUE_INVALID")
			if cfg != before {
				t.Fatalf("失败后配置被修改：%+v", cfg)
			}
		})
	}
}

func TestSetRejectsUnknownKey(t *testing.T) {
	cfg := Default()
	err := Set(&cfg, "price", "1")
	requireCode(t, err, "CONFIG_KEY_UNKNOWN")
}

func TestSetRejectsNilConfig(t *testing.T) {
	err := Set(nil, "region", "ap-guangzhou")
	requireCode(t, err, "CONFIG_NIL")
}

func TestGetRejectsUnknownKey(t *testing.T) {
	_, err := Get(Default(), "price")
	requireCode(t, err, "CONFIG_KEY_UNKNOWN")
}

func TestSetTrimsWhitespace(t *testing.T) {
	cfg := Default()
	if err := Set(&cfg, " region ", " ap-shanghai "); err != nil {
		t.Fatalf("Set 出错：%v", err)
	}
	if cfg.Region != "ap-shanghai" {
		t.Fatalf("region = %q，期望 ap-shanghai", cfg.Region)
	}
	if err := Set(&cfg, "listen_port", " 2080 "); err != nil {
		t.Fatalf("Set 端口出错：%v", err)
	}
	if cfg.ListenPort != 2080 {
		t.Fatalf("listen_port = %d，期望 2080", cfg.ListenPort)
	}
}
