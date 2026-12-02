package bootstrap

import (
	"context"

	"github.com/omwk/go-admin-api/internal/modules/gateway"
	"github.com/omwk/go-admin-api/internal/modules/integration"
)

type gatewayProxyExecutor struct{ service *integration.Service }

func (e gatewayProxyExecutor) ExecuteProxy(ctx context.Context, input gateway.ProxyRequest) (gateway.ProxyResponse, error) {
	result, err := e.service.Proxy(ctx, integration.ProxyInput{
		TenantID: input.TenantID, IntegrationID: input.IntegrationID, EndpointID: input.EndpointID,
		TraceID: input.TraceID, PathValues: input.PathValues, Query: input.Query, Body: input.Body,
	})
	if err != nil {
		return gateway.ProxyResponse{}, err
	}
	return gateway.ProxyResponse{StatusCode: result.StatusCode, Body: result.Body, RequestBytes: result.RequestBytes, Failure: result.Failure, Message: result.Message}, nil
}

var _ gateway.ProxyExecutor = gatewayProxyExecutor{}
