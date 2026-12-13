package config

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

var keyNames []string
var fieldIndex = make(map[string]int)

func init() {
	typ := reflect.TypeFor[Config]()
	for index := range typ.NumField() {
		key, _, _ := strings.Cut(typ.Field(index).Tag.Get("json"), ",")
		if key != "version" && key != "" && key != "-" {
			keyNames = append(keyNames, key)
			fieldIndex[key] = index
		}
	}
}

// Keys 按固定顺序返回全部可读写键。
func Keys() []string {
	return slices.Clone(keyNames)
}

func (cfg *Config) field(key string) (reflect.Value, error) {
	index, ok := fieldIndex[key]
	if !ok {
		return reflect.Value{}, newError("CONFIG_KEY_UNKNOWN", fmt.Sprintf("未知配置键：%s。可用键：%s。", key, strings.Join(keyNames, "、")), nil)
	}
	return reflect.ValueOf(cfg).Elem().Field(index), nil
}

// Set 解析并校验单个键的值，校验通过后写回 cfg。
func Set(cfg *Config, key, value string) error {
	if cfg == nil {
		return newError("CONFIG_NIL", "Set 收到空的配置指针。", nil)
	}
	key = strings.TrimSpace(key)
	next := *cfg
	field, err := next.field(key)
	if err != nil {
		return err
	}
	trimmed := strings.TrimSpace(value)
	switch field.Kind() {
	case reflect.String:
		field.SetString(trimmed)
	case reflect.Int:
		number, err := strconv.Atoi(trimmed)
		if err != nil {
			return newError("CONFIG_VALUE_INVALID", fmt.Sprintf("%s %q 不是合法整数。", key, value), err)
		}
		field.SetInt(int64(number))
	case reflect.Float64:
		number, err := strconv.ParseFloat(trimmed, 64)
		if err != nil {
			return newError("CONFIG_VALUE_INVALID", fmt.Sprintf("%s %q 不是合法数字。", key, value), err)
		}
		field.SetFloat(number)
	default:
		return invalidValue("配置键 %s 的类型为 %s。", key, field.Type())
	}
	if err := next.validate(key, value); err != nil {
		return err
	}
	*cfg = next
	return nil
}

// Get 返回单个键的终端显示值。
func Get(cfg Config, key string) (string, error) {
	field, err := cfg.field(strings.TrimSpace(key))
	if err != nil {
		return "", err
	}
	if field.Kind() == reflect.Float64 {
		return formatFloat(field.Float()), nil
	}
	return fmt.Sprint(field.Interface()), nil
}
