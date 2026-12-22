package main

import (
	"fmt"
	"os"

	"github.com/Hacinsl/Meowpick-AutoReview/log"
)

func main() {
	os.Exit(run())
}

// run 返回进程退出码：正常完成为 0；审核过程中有提案处理失败为 1
func run() int {
	if err := log.InitFileLogger(); err != nil {
		log.Error("Failed to initialize file logger: %s.", err)
	}
	defer closeFileLogger()

	log.Info("Starting Meowpick AutoReview")

	cfg, err := LoadConfig("config.json")
	if err != nil {
		log.Error("Failed to get config: %s", err)
		panic(fmt.Errorf("Failed to get config: %w", err))
	}

	return NewApp(cfg).Run()
}

func closeFileLogger() {
	err := log.CloseFileLogger()
	if err != nil {
		log.Warn("Failed to close log file: %s", err)
	}
}
