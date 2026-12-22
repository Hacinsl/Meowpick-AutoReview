package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Hacinsl/Meowpick-AutoReview/log"
)

// BatchProcessor 负责批量审核提案并调用通过、拒绝接口。
type BatchProcessor struct {
	meow     *MeowClient
	reviewer *Reviewer
}

// NewBatchProcessor 创建批量审核处理器。
func NewBatchProcessor(meow *MeowClient, reviewer *Reviewer) *BatchProcessor {
	return &BatchProcessor{meow: meow, reviewer: reviewer}
}

// Process 批量审核提案。
// 逐条调用 Reviewer.Review 校验课程信息：通过则调用后端审批接口通过，
// 未通过则携带审核产生的拒绝原因调用后端拒绝接口。
// 单条提案审核或接口调用失败不会中断其余提案，最终合并返回所有错误。
func (b *BatchProcessor) Process(proposals []*Proposal) error {
	log.Info("Reviewing %d proposal(s)", len(proposals))
	var errs []error
	passedCount, rejectedCount, failedCount := 0, 0, 0
	for _, p := range proposals {
		if p == nil {
			failedCount++
			errs = append(errs, fmt.Errorf("review proposals: nil proposal"))
			continue
		}
		result, err := b.reviewer.Review(p)
		if err != nil {
			failedCount++
			errs = append(errs, fmt.Errorf("review proposal %s: %w", p.ID, err))
			continue
		}
		if result.Passed {
			if err := b.meow.Approve(p); err != nil {
				failedCount++
				errs = append(errs, err)
				continue
			}
			passedCount++
			continue
		}
		reason := result.Reason
		if strings.TrimSpace(reason) == "" {
			reason = "提案课程信息未通过自动审核"
		}
		reason = fmt.Sprintf("[自动审核] 您好，该提案未通过自动审核，原因：%s 请核对信息后再次尝试，感谢您的贡献！", reason)
		if err := b.meow.Reject(p, reason); err != nil {
			failedCount++
			errs = append(errs, err)
			continue
		}
		rejectedCount++
	}
	log.Info("Proposal review finished: total=%d, passed=%d, rejected=%d, failed=%d",
		len(proposals), passedCount, rejectedCount, failedCount)
	return errors.Join(errs...)
}
