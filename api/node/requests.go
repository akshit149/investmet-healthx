package node

import (
	"fmt"

	"github.com/InvestNetwork/investnet-blockchain/types"
	"github.com/gin-gonic/gin"
)

type RequestGetNode struct {
	URI struct {
		Addr string `uri:"addr"`
	}
	Query struct {
		Verbose bool `form:"verbose"`
	}
}

func NewRequestGetNode(ctx *gin.Context) (req *RequestGetNode, err error) {
	req = &RequestGetNode{}
	if err = ctx.ShouldBindUri(&req.URI); err != nil {
		return nil, fmt.Errorf("failed to bind uri: %w", err)
	}
	if _, err := types.NodeAddressFromBech32(req.URI.Addr); err != nil {
		return nil, fmt.Errorf("failed to parse addr: %w", err)
	}
	if err = ctx.ShouldBindQuery(&req.Query); err != nil {
		return nil, fmt.Errorf("failed to bind query: %w", err)
	}

	return req, nil
}

type RequestGetNodes struct {
	Query struct {
		Limit   int    `form:"limit"`
		Offset  int    `form:"offset"`
		Status  string `form:"status"`
		Verbose bool   `form:"verbose"`
	}
}

func NewRequestGetNodes(ctx *gin.Context) (req *RequestGetNodes, err error) {
	req = &RequestGetNodes{}
	if err = ctx.ShouldBindQuery(&req.Query); err != nil {
		return nil, fmt.Errorf("failed to bind query: %w", err)
	}

	return req, nil
}

type RequestGetNodeHistory struct {
	URI struct {
		Addr string `uri:"addr"`
	}
	Query struct {
		Limit   int  `form:"limit"`
		Verbose bool `form:"verbose"`
	}
}

func NewRequestGetNodeHistory(ctx *gin.Context) (req *RequestGetNodeHistory, err error) {
	req = &RequestGetNodeHistory{}
	if err = ctx.ShouldBindUri(&req.URI); err != nil {
		return nil, fmt.Errorf("failed to bind uri: %w", err)
	}
	if _, err := types.NodeAddressFromBech32(req.URI.Addr); err != nil {
		return nil, fmt.Errorf("failed to parse addr: %w", err)
	}
	if err = ctx.ShouldBindQuery(&req.Query); err != nil {
		return nil, fmt.Errorf("failed to bind query: %w", err)
	}

	return req, nil
}

type RequestInspectNode struct {
	Body struct {
		Addr string `json:"addr"`
	}
}

func NewRequestInspectNode(ctx *gin.Context) (req *RequestInspectNode, err error) {
	req = &RequestInspectNode{}
	if err = ctx.ShouldBindJSON(&req.Body); err != nil {
		return nil, fmt.Errorf("failed to bind json: %w", err)
	}

	if _, err := types.NodeAddressFromBech32(req.Body.Addr); err != nil {
		return nil, fmt.Errorf("failed to parse addr: %w", err)
	}

	return req, nil
}
