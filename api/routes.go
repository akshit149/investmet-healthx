package api

import (
	"github.com/gin-gonic/gin"

	"github.com/InvestNetwork/investnet-dvpnhealthx/api/node"
	"github.com/InvestNetwork/investnet-dvpnhealthx/core"
)

func RegisterRoutes(r gin.IRouter, c *core.Context) {
	node.RegisterRoutes(r, c)
}
