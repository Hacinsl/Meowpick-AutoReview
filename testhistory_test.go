package main

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Hacinsl/Meowpick-AutoReview/log"
	httputils "github.com/Hacinsl/httpUtils"
)

// historyReviewSampleSize 历史已审核提案抽样数量
const historyReviewSampleSize = 20

// proposalListData 对应后端 dto.ListProposalResp 的 data 部分
type proposalListData struct {
	Total     int64       `json:"total"`
	Proposals []*Proposal `json:"proposals"`
}

type proposalListResponse struct {
	Code int              `json:"code"`
	Msg  string           `json:"msg"`
	Data proposalListData `json:"data"`
}

// listProposalsByStatus 按状态分页查询提案（只读接口 GET /api/proposal/list）。
// 管理员可以按 status 筛选 approved、rejected 等状态。
func listProposalsByStatus(session *AdminSession, status string, page, pageSize int64) (*proposalListData, error) {
	if session == nil || strings.TrimSpace(session.Token) == "" {
		return nil, fmt.Errorf("admin session is empty")
	}
	if c == nil || strings.TrimSpace(c.MeowAPIBase) == "" {
		return nil, fmt.Errorf("meowAPIBase is not configured")
	}
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 10
	}

	form := url.Values{
		"status":   {status},
		"page":     {strconv.FormatInt(page, 10)},
		"pageSize": {strconv.FormatInt(pageSize, 10)},
	}
	headers := map[string]string{
		"Authorization": "Bearer " + session.Token,
	}
	apiBaseURL := strings.TrimRight(strings.TrimSpace(c.MeowAPIBase), "/")

	resp, err := httputils.Get[proposalListResponse](
		apiBaseURL+"/api/proposal/list", &form, nil, &headers,
	)
	if err != nil {
		return nil, fmt.Errorf("request proposal list: %w", err)
	}
	if resp.Code != 0 {
		return nil, fmt.Errorf("api error code=%d msg=%s", resp.Code, resp.Msg)
	}

	data := resp.Data
	if data.Proposals == nil {
		data.Proposals = []*Proposal{}
	}
	return &data, nil
}

// fetchReviewedHistoryProposals 抓取已通过和已拒绝的历史提案并交替合并，
// 使样本同时覆盖两种审核结论，最多返回 limit 条。
func fetchReviewedHistoryProposals(session *AdminSession, limit int) ([]*Proposal, error) {
	if limit <= 0 {
		return []*Proposal{}, nil
	}
	approved, err := listProposalsByStatus(session, "approved", 1, int64(limit))
	if err != nil {
		return nil, err
	}
	rejected, err := listProposalsByStatus(session, "rejected", 1, int64(limit))
	if err != nil {
		return nil, err
	}

	result := make([]*Proposal, 0, limit)
	for i := 0; len(result) < limit && (i < len(approved.Proposals) || i < len(rejected.Proposals)); i++ {
		if i < len(approved.Proposals) {
			result = append(result, approved.Proposals[i])
			if len(result) >= limit {
				break
			}
		}
		if i < len(rejected.Proposals) {
			result = append(result, rejected.Proposals[i])
			if len(result) >= limit {
				break
			}
		}
	}
	return result, nil
}

// TestReviewHistoryProposals 抓取最多 20 条已审核（approved/rejected）的历史提案，
// 仅调用 reviewProposal 计算本工具的审核结论并与数据库中的状态对照，不做任何通过、拒绝或修改操作。
// 需要配置 meowAPIBase、meowAPIKey、uuid、ssoServerAPIBase，配置不完整时跳过。
func TestReviewHistoryProposals(t *testing.T) {
	conf := realTestConfig(t)
	c = conf

	debug := false
	log.EnableDebug = &debug

	// 重置懒加载的 byyt 客户端，避免复用其他测试留下的状态
	byytClientMu.Lock()
	byytClient = nil
	byytClientMu.Unlock()

	session, err := getAdminSession()
	if err != nil {
		if strings.Contains(err.Error(), "not configured") {
			t.Skipf("set meowAPIBase and meowAPIKey to run history review test: %v", err)
		}
		t.Fatalf("Failed to get admin session: %v", err)
	}

	proposals, err := fetchReviewedHistoryProposals(session, historyReviewSampleSize)
	if err != nil {
		t.Fatalf("Failed to fetch reviewed proposals: %v", err)
	}
	if len(proposals) == 0 {
		t.Skip("no reviewed proposals found")
	}
	if len(proposals) < historyReviewSampleSize {
		t.Logf("Only %d reviewed proposal(s) available", len(proposals))
	}

	var matchedCount, mismatchCount, errorCount int
	for i, p := range proposals {
		if p == nil {
			continue
		}
		expectedPassed := strings.EqualFold(strings.TrimSpace(p.Status), "approved")

		// reviewProposal 会就地修正课程信息，先记录原始内容用于对照输出
		var (
			courseName       string
			courseCode       string
			courseCategory   string
			courseDepartment string
			campuses         string
			teacherNames     string
		)
		if p.Course != nil {
			courseName = strings.TrimSpace(p.Course.Name)
			courseCode = strings.TrimSpace(p.Course.Code)
			courseCategory = strings.TrimSpace(p.Course.Category)
			courseDepartment = strings.TrimSpace(p.Course.Department)
			campuses = strings.Join(p.Course.Campuses, "/")
			names := make([]string, 0, len(p.Course.Teachers))
			for _, teacher := range p.Course.Teachers {
				if teacher == nil {
					continue
				}
				names = append(names, strings.TrimSpace(teacher.Name))
			}
			teacherNames = strings.Join(names, "、")
		}

		passed, reason, err := reviewProposal(p)
		if err != nil {
			errorCount++
			t.Errorf("提案 #%d (%s) 审核调用失败：%v", i+1, p.ID, err)
			continue
		}

		if passed == expectedPassed {
			matchedCount++
			t.Logf("√ 提案 #%d %s 状态=%s 与本工具审核结果一致（passed=%v）",
				i+1, p.ID, strings.TrimSpace(p.Status), passed)
			continue
		}

		mismatchCount++
		expectedText := "rejected(建议拒绝)"
		if expectedPassed {
			expectedText = "approved(建议通过)"
		}
		resultText := "拒绝"
		if passed {
			resultText = "通过"
		}
		t.Errorf("× 提案 #%d %s 历史状态=%s，本工具结论=%s；原因=%q；原始课程：名称=%q 代码=%q 类别=%q 院系=%q 校区=%q 教师=%q",
			i+1, p.ID, expectedText, resultText, strings.TrimSpace(reason),
			courseName, courseCode, courseCategory, courseDepartment, campuses, teacherNames)
	}

	t.Logf("历史提案对照完成：共 %d 条，一致 %d 条，不一致 %d 条，调用失败 %d 条",
		len(proposals), matchedCount, mismatchCount, errorCount)
}
