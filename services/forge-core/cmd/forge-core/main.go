// Package main 是 forge-core（平台核心业务服务）的可执行入口，后续将在此装配配置、迁移、HTTP 与后台任务。
package main

import (
	"fmt"

	"github.com/crane199709/saas-forge-go/sdk"
)

func main() {
	fmt.Printf("forge-core (sdk %s)\n", sdk.Version)
}
