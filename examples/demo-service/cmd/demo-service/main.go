// Package main 是 demo-service（基于 Forge SDK 构建的示例 Business Service）的可执行入口。
package main

import (
	"fmt"

	"github.com/crane199709/saas-forge-go/sdk"
)

func main() {
	fmt.Printf("demo-service (sdk %s)\n", sdk.Version)
}
