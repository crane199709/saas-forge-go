// Package main 是 forge-gateway（统一认证与反向代理网关）的可执行入口。
package main

import (
	"fmt"

	"github.com/crane199709/saas-forge-go/sdk"
)

func main() {
	fmt.Printf("forge-gateway (sdk %s)\n", sdk.Version)
}
