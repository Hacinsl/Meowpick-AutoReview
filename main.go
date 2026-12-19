package main

import (
	"fmt"
	"os"

	"github.com/Hacinsl/Meowpick-AutoReview/log"
)

var c *config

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

	var err error
	c, err = getConfig()
	if err != nil {
		log.Error("Failed to get config: %s", err)
		panic(fmt.Errorf("Failed to get config: %w", err))
	}

	session, err := getAdminSession()
	if err != nil {
		log.Error("Failed to get admin session: %s", err)
		panic(fmt.Errorf("Failed to get admin session: %w", err))
	}

	list, err := listPendingProposals(session)
	if err != nil {
		log.Error("Failed to list proposals: %s", err)
		panic(fmt.Errorf("Failed to list proposals: %w", err))
	}
	log.Info("Fetched %d pending proposal(s)", len(list.Proposals))

	if len(list.Proposals) == 0 {
		log.Info("No pending proposals, exiting")
		return 0
	}

	if _, err = getByytClient(); err != nil {
		log.Error("Failed to initialize byyt client: %s", err)
		panic(fmt.Errorf("Failed to initialize byyt client: %w", err))
	}

	if err = reviewProposals(session, list.Proposals); err != nil {
		log.Error("Review proposals finished with errors: %s", err)
		return 1
	}
	log.Info("Review proposals finished successfully")
	return 0
}

func closeFileLogger() {
	err := log.CloseFileLogger()
	if err != nil {
		log.Warn("Failed to close log file: %s", err)
	}
}
