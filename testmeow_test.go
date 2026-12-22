package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Hacinsl/Meowpick-AutoReview/log"
)

// TestMeowAdminLoginAndListPending 测试 API Key 换取 JWT 以及携带该 JWT 拉取待审核列表。
// 需要配置 meowAPIBase 与 meowAPIKey，配置不完整时跳过。
func TestMeowAdminLoginAndListPending(t *testing.T) {
	conf := realTestConfig(t)

	debug := false
	log.EnableDebug = &debug

	client := NewMeowClient(conf)
	if err := client.Login(); err != nil {
		if strings.Contains(err.Error(), "not configured") {
			t.Skipf("set meowAPIBase and meowAPIKey to run admin login test: %v", err)
		}
		t.Fatalf("Failed to exchange api key for token: %v", err)
	}
	if strings.TrimSpace(client.Token()) == "" {
		t.Fatal("Admin session token is empty")
	}
	if strings.TrimSpace(client.UserID()) == "" {
		t.Fatal("Admin session user ID is empty")
	}
	log.Info("Admin login succeeded: userId=%s", client.UserID())

	list, err := client.ListPending()
	if err != nil {
		t.Fatalf("Failed to list pending proposals with admin token: %v", err)
	}
	if list == nil || list.Proposals == nil {
		t.Fatal("Pending proposal list is nil")
	}
	log.Info("Fetched %d pending proposal(s), total=%d", len(list.Proposals), list.Total)
	if int64(len(list.Proposals)) != list.Total {
		log.Warn("Pending proposal count %d differs from total %d", len(list.Proposals), list.Total)
	}
}

// TestMeowReviewPendingProposals 模仿 main 的流程：读取配置、获取管理员会话、
// 拉取全部待审核提案，并逐条调用 reviewProposal 生成审核意见。
// 与 main 不同，这里只以 INFO 日志输出审核意见，不调用通过或拒绝接口。
// 需要配置 meowAPIBase 与 meowAPIKey，配置不完整时跳过。
func TestMeowReviewPendingProposals(t *testing.T) {
	conf := realTestConfig(t)

	// 日志只保留 INFO 及以上等级，避免其他测试打开过的 DEBUG 日志影响输出
	debug := true
	log.EnableDebug = &debug

	client := NewMeowClient(conf)
	if err := client.Login(); err != nil {
		if strings.Contains(err.Error(), "not configured") {
			t.Skipf("set meowAPIBase and meowAPIKey to run pending proposal review: %v", err)
		}
		t.Fatalf("Failed to get admin session: %v", err)
	}

	list, err := client.ListPending()
	if err != nil {
		t.Fatalf("Failed to list proposals: %v", err)
	}
	log.Info("Fetched %d pending proposal(s)", len(list.Proposals))

	reviewer := NewReviewer(NewLessonRepo(conf), NewTeacherTitleService(conf))
	var passedCount, rejectedCount, errorCount int
	for i, p := range list.Proposals {
		if p == nil {
			log.Info("Proposal #%d skipped: nil proposal", i+1)
			continue
		}
		log.Info("Reviewing proposal #%d: id=%s title=%q", i+1, p.ID, strings.TrimSpace(p.Title))

		result, err := reviewer.Review(p)
		if err != nil {
			errorCount++
			log.Info("Proposal %s review error: %v", p.ID, err)
			continue
		}

		if result.Passed {
			passedCount++
		} else {
			rejectedCount++
		}
		log.Info("Proposal %s review opinion: %s", p.ID, buildReviewOpinion(p, result.Passed, result.Reason))
	}

	log.Info("Review finished: %d passed, %d rejected, %d error(s)",
		passedCount, rejectedCount, errorCount)
}

// buildReviewOpinion 根据 reviewProposal 的结果生成审核意见文本
func buildReviewOpinion(p *Proposal, passed bool, reason string) string {
	var name, code string
	if p != nil && p.Course != nil {
		name = strings.TrimSpace(p.Course.Name)
		code = strings.TrimSpace(p.Course.Code)
	}
	if passed {
		return fmt.Sprintf("建议通过（课程：%s %s）", name, code)
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "提案课程信息未通过自动审核"
	}
	return fmt.Sprintf("建议拒绝（课程：%s %s），原因：%s", name, code, reason)
}
