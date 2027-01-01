package config

import (
	"errors"
	"fmt"
	"os"
)

// ErrNotCurrentContext means a context is not the config file's current one, so its
// tokens cannot be saved: Save only encrypts the current context's tokens.
var ErrNotCurrentContext = errors.New("the context is not the current context in the config file")

// SaveRotatedRefreshToken replaces usedRefreshToken with newRefreshToken for context
// contextName in the config file, for a command that spent the stored refresh token
// partway through (the platform accepts each one once). It reloads the file rather
// than saving c, which was loaded at startup and would overwrite anything another
// command changed since, and it changes only that context's refresh token: its
// session token on disk is left as is.
//
// The file is left alone, with an error, if it does not exist, if the context no
// longer exists there, if it is not the file's current context (ErrNotCurrentContext),
// or if the file no longer holds usedRefreshToken, which means another command has
// already rotated it and its token is the live one.
func (c *Config) SaveRotatedRefreshToken(contextName, usedRefreshToken, newRefreshToken string) error {
	filename := c.GetFilename()
	// Load writes a default config when the file is missing; never create one here.
	if _, err := os.Stat(filename); err != nil {
		return err
	}

	onDisk := New()
	onDisk.Filename = filename
	onDisk.IsTest = c.IsTest
	if err := onDisk.Load(); err != nil {
		return err
	}
	if onDisk.Contexts[contextName] == nil {
		return fmt.Errorf(`context "%s" no longer exists`, contextName)
	}
	if onDisk.CurrentContext != contextName {
		return ErrNotCurrentContext
	}
	// Mirror the startup load, so Save encrypts the tokens and secrets exactly once.
	if err := onDisk.DecryptCredentials(); err != nil {
		return err
	}
	if err := onDisk.DecryptContextStates(); err != nil {
		return err
	}

	state := onDisk.Context().GetState()
	if state == nil || state.AuthRefreshToken != usedRefreshToken {
		return fmt.Errorf("the saved refresh token has changed since it was loaded")
	}
	state.AuthRefreshToken = newRefreshToken
	return onDisk.Save()
}
