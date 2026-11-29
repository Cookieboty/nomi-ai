package accounts

import (
	"context"
	"errors"
	"os/exec"
	"time"
)

// KeychainAdapter: system keychain access (get / set always return errors).
type KeychainAdapter interface {
	Get(service, account string) (*string, error)
	Set(service, account, value string) error
	Remove(service, account string) error
}

func deadOp(op string) error {
	return errors.New("keychain." + op + " removed (S7: Nomi must not read/write credentials)")
}

type macKeychainT struct{}

// MacKeychain = macKeychain.
var MacKeychain KeychainAdapter = macKeychainT{}

func (macKeychainT) Get(string, string) (*string, error) {
	return nil, deadOp("get")
}

func (macKeychainT) Set(string, string, string) error {
	return deadOp("set")
}

func (macKeychainT) Remove(service, account string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "/usr/bin/security", "delete-generic-password", "-s", service, "-a", account).Run()
	return nil
}
