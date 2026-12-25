//go:build !windows

package reporter

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

func tryLock(f *os.File) (bool, error) {
	e := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	return errors.Is(e, syscall.EWOULDBLOCK), e
}
func attachConsole()    {}
func alert(error, bool) {}
func configure(c *Config, path string, test func(Config) error) (bool, error) {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if err = c.save(path); err != nil {
			return false, err
		}
	}
	fmt.Println("请编辑配置文件", path)
	return false, nil
}
