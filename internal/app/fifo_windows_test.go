//go:build windows

package app

import "errors"

func makeFIFO(string) error {
	return errors.New("Windows 不支持命名管道")
}
