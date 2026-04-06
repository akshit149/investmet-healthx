package core

import (
	"errors"
	"sync"

	"github.com/InvestNetwork/investnet-go-sdk/core"

	"github.com/InvestNetwork/investnet-dvpnhealthx/database"
)

type Context struct {
	client     *core.Client
	store      *database.Store
	walletPool chan *SessionWallet
	sealed     bool
	fm         sync.RWMutex
}

func NewContext() *Context {
	return &Context{}
}

// Seal marks the context as sealed, preventing further modifications.
func (c *Context) Seal() *Context {
	c.sealed = true

	return c
}

func (c *Context) Client() *core.Client {
	c.fm.RLock()
	defer c.fm.RUnlock()

	return c.client
}

func (c *Context) WithClient(cc *core.Client) *Context {
	c.checkSealed()
	c.client = cc

	return c
}

func (c *Context) Store() *database.Store {
	c.fm.RLock()
	defer c.fm.RUnlock()

	return c.store
}

func (c *Context) WithStore(store *database.Store) *Context {
	c.checkSealed()
	c.store = store

	return c
}

func (c *Context) Close() error {
	c.fm.RLock()
	store := c.store
	c.fm.RUnlock()

	if store == nil {
		return nil
	}

	return store.Close()
}

// checkSealed verifies if the context is sealed to prevent modification.
func (c *Context) checkSealed() {
	if c.sealed {
		panic(errors.New("context is sealed"))
	}
}
