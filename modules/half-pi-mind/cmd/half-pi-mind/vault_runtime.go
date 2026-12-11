package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/config"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

var errVaultDisabledForLocalTools = errors.New("secret vault is disabled while unisolated Mind-local tools are enabled; set server.allow_local_tools=false to enable the vault")

func requestsLocalTools(cfg *config.Config, replMode bool) bool {
	if cfg.Server.AllowLocalTools != nil {
		return *cfg.Server.AllowLocalTools
	}
	return replMode
}

func canEnableUnisolatedLocalTools(db *store.Store, keyPath string) (bool, error) {
	if _, configured := os.LookupEnv(vault.MasterKeyEnv); configured {
		return false, nil
	}
	if _, err := os.Lstat(keyPath); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("inspect vault key path: %w", err)
	}
	hasVaultState, err := db.HasVaultState()
	return !hasVaultState && err == nil, err
}
