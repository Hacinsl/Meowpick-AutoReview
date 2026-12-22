package main

import (
	"fmt"

	"github.com/Hacinsl/Meowpick-AutoReview/log"
)

// App 负责按顺序装配各服务并执行一次自动审核。
type App struct {
	cfg *Config
}

// NewApp 创建应用实例。
func NewApp(cfg *Config) *App {
	return &App{cfg: cfg}
}

// Run 执行一次完整的自动审核流程，返回进程退出码。
func (a *App) Run() int {
	meow := NewMeowClient(a.cfg)

	if err := meow.Login(); err != nil {
		log.Error("Failed to get admin session: %s", err)
		panic(fmt.Errorf("Failed to get admin session: %w", err))
	}

	list, err := meow.ListPending()
	if err != nil {
		log.Error("Failed to list proposals: %s", err)
		panic(fmt.Errorf("Failed to list proposals: %w", err))
	}
	log.Info("Fetched %d pending proposal(s)", len(list.Proposals))

	if len(list.Proposals) == 0 {
		log.Info("No pending proposals, exiting")
		return 0
	}

	lessons := NewLessonRepo(a.cfg)
	if err := lessons.Init(); err != nil {
		log.Error("Failed to initialize byyt client: %s", err)
		panic(fmt.Errorf("Failed to initialize byyt client: %w", err))
	}

	reviewer := NewReviewer(lessons, NewTeacherTitleService(a.cfg))
	batch := NewBatchProcessor(meow, reviewer)
	if err := batch.Process(list.Proposals); err != nil {
		log.Error("Review proposals finished with errors: %s", err)
		return 1
	}
	log.Info("Review proposals finished successfully")
	return 0
}
