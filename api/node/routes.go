package node

import (
	"github.com/gin-gonic/gin"

	"github.com/InvestNetwork/investnet-dvpnhealthx/core"
)

func RegisterRoutes(r gin.IRouter, c *core.Context) {
	r.GET("/health/nodes", handlerGetLatestNodes(c))
	r.GET("/health/nodes/:addr", handlerGetLatestNode(c))
	r.GET("/health/nodes/:addr/history", handlerGetNodeHistory(c))

	r.GET("/nodes/:addr", handlerGetNode(c))
	r.GET("/nodes", handlerGetNodes(c))
	r.POST("/nodes", handlerInspectNode(c))
}
