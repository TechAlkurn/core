package config

import (
	"os"
	"strconv"
	"sync"
	"time"

	"google.golang.org/grpc"

	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/credentials/insecure"
)

var (
	grpcOnce sync.Once
	GRPC     *grpc.ClientConn
)

// defaultGrpcMaxMsgSize replaces gRPC's 4 MiB receive limit, which large
// responses (e.g. CMS pages with rich content) exceed.
const defaultGrpcMaxMsgSize = 64 << 20

// GrpcMaxMsgSize returns the max gRPC message size in bytes, from
// GRPC_MAX_MSG_SIZE_MB when set to a positive integer, else 64 MiB.
// Use it for both the client call options and the server options.
func GrpcMaxMsgSize() int {
	if v, err := strconv.Atoi(os.Getenv("GRPC_MAX_MSG_SIZE_MB")); err == nil && v > 0 {
		return v << 20
	}
	return defaultGrpcMaxMsgSize
}

func InitGrpcClient() {
	grpcOnce.Do(func() {
		target := os.Getenv("GRPC_TARGETS")
		if target == "" {
			port := os.Getenv("GRPC_PORT")
			if port == "" {
				port = "50050"
			}
			target = "localhost:" + port
			Log.Warnf("GRPC_TARGETS not set, defaulting to %s", target)
		}
		conn, err := grpc.NewClient(
			target,
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithUnaryInterceptor(GrpcAuthClientUnary),
			grpc.WithStreamInterceptor(GrpcAuthClientStream),
			grpc.WithDefaultCallOptions(
				grpc.MaxCallRecvMsgSize(GrpcMaxMsgSize()),
				grpc.MaxCallSendMsgSize(GrpcMaxMsgSize()),
			),
			grpc.WithDefaultServiceConfig(`{"loadBalancingConfig": [{"round_robin":{}}]}`),
			grpc.WithConnectParams(grpc.ConnectParams{
				MinConnectTimeout: 15 * time.Second,
				Backoff: backoff.Config{
					BaseDelay:  1.0 * time.Second,
					Multiplier: 1.6,
					MaxDelay:   30 * time.Second,
				},
			}),
		)
		if err != nil {
			Log.Fatalf("Failed to create gRPC client: %v", err)
		}
		GRPC = conn
	})
}
