package main

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/Hacinsl/Meowpick-AutoReview/log"
	httputils "github.com/Hacinsl/httpUtils"
)

// approveProposalRequest 对应后端 dto.ToggleProposalReq
type approveProposalRequest struct {
	Title       string          `json:"title,omitempty"`
	FinalCourse *ProposalCourse `json:"finalCourse,omitempty"`
}

type approveProposalData struct {
	Proposal    bool  `json:"proposal"`
	ProposalCnt int64 `json:"proposalCnt"`
}

type approveProposalResponse struct {
	Code int                 `json:"code"`
	Msg  string              `json:"msg"`
	Data approveProposalData `json:"data"`
}

// rejectProposalRequest 对应后端 dto.RejectProposalReq
type rejectProposalRequest struct {
	Reason string `json:"reason"`
}

type rejectProposalData struct {
	Rejected     bool  `json:"rejected"`
	PendingCount int64 `json:"pendingCount"`
}

type rejectProposalResponse struct {
	Code int                `json:"code"`
	Msg  string             `json:"msg"`
	Data rejectProposalData `json:"data"`
}

// approveProposal 调用后端审批接口，将通过审核的提案置为 approved。
// 请求会携带 p.Course 作为 finalCourse，从而保留 reviewProposal 自动修正后的课程信息。
func approveProposal(session *AdminSession, p *Proposal) error {
	if session == nil || strings.TrimSpace(session.Token) == "" {
		return fmt.Errorf("admin session is empty")
	}
	if p == nil {
		return fmt.Errorf("approve proposal: proposal is nil")
	}
	if strings.TrimSpace(p.ID) == "" {
		return fmt.Errorf("approve proposal: proposal id is empty")
	}
	if c == nil || strings.TrimSpace(c.MeowAPIBase) == "" {
		return fmt.Errorf("meowAPIBase is not configured")
	}
	apiBaseURL := strings.TrimRight(strings.TrimSpace(c.MeowAPIBase), "/")
	apiURL := apiBaseURL + "/api/proposal/" + url.PathEscape(p.ID) + "/approve"
	headers := map[string]string{
		"Authorization": "Bearer " + session.Token,
	}

	req := approveProposalRequest{FinalCourse: p.Course}
	if title := strings.TrimSpace(p.Title); title != "" {
		req.Title = title
	}

	resp, err := httputils.PostJSON[approveProposalResponse](apiURL, req, nil, &headers)
	if err != nil {
		return fmt.Errorf("approve proposal %s: %w", p.ID, err)
	}
	if resp.Code != 0 {
		return fmt.Errorf("approve proposal %s: api error code=%d msg=%s", p.ID, resp.Code, resp.Msg)
	}
	if !resp.Data.Proposal {
		return fmt.Errorf("approve proposal %s: backend did not approve proposal", p.ID)
	}
	log.Info("Approved proposal %s", p.ID)
	return nil
}

// rejectProposal 调用后端拒绝接口，将提案置为 rejected 并写入拒绝原因。
func rejectProposal(session *AdminSession, p *Proposal, reason string) error {
	if session == nil || strings.TrimSpace(session.Token) == "" {
		return fmt.Errorf("admin session is empty")
	}
	if p == nil {
		return fmt.Errorf("reject proposal: proposal is nil")
	}
	if strings.TrimSpace(p.ID) == "" {
		return fmt.Errorf("reject proposal: proposal id is empty")
	}
	if c == nil || strings.TrimSpace(c.MeowAPIBase) == "" {
		return fmt.Errorf("meowAPIBase is not configured")
	}
	apiBaseURL := strings.TrimRight(strings.TrimSpace(c.MeowAPIBase), "/")
	apiURL := apiBaseURL + "/api/proposal/" + url.PathEscape(p.ID) + "/reject"
	headers := map[string]string{
		"Authorization": "Bearer " + session.Token,
	}

	req := rejectProposalRequest{Reason: reason}
	resp, err := httputils.PostJSON[rejectProposalResponse](apiURL, req, nil, &headers)
	if err != nil {
		return fmt.Errorf("reject proposal %s: %w", p.ID, err)
	}
	if resp.Code != 0 {
		return fmt.Errorf("reject proposal %s: api error code=%d msg=%s", p.ID, resp.Code, resp.Msg)
	}
	if !resp.Data.Rejected {
		return fmt.Errorf("reject proposal %s: backend did not reject proposal", p.ID)
	}
	log.Info("Rejected proposal %s: %s", p.ID, reason)
	return nil
}

// reviewProposals 批量审核提案。
// 逐个调用 reviewProposal 校验课程信息：通过则调用后端审批接口通过，
// 未通过则携带 reviewProposal 产生的拒绝原因调用后端拒绝接口。
// 单条提案审核或接口调用失败不会中断其余提案，最终合并返回所有错误。
func reviewProposals(session *AdminSession, proposals []*Proposal) error {
	log.Info("Reviewing %d proposal(s)", len(proposals))
	var errs []error
	passedCount, rejectedCount, failedCount := 0, 0, 0
	for _, p := range proposals {
		if p == nil {
			failedCount++
			errs = append(errs, fmt.Errorf("review proposals: nil proposal"))
			continue
		}
		passed, reason, err := reviewProposal(p)
		if err != nil {
			failedCount++
			errs = append(errs, fmt.Errorf("review proposal %s: %w", p.ID, err))
			continue
		}
		if passed {
			if err := approveProposal(session, p); err != nil {
				failedCount++
				errs = append(errs, err)
				continue
			}
			passedCount++
			continue
		}
		if strings.TrimSpace(reason) == "" {
			reason = "提案课程信息未通过自动审核"
		}
		reason = fmt.Sprintf("[自动审核] 您好，该提案未通过自动审核，原因：%s 请核对信息后再次尝试，感谢您的贡献！", reason)
		if err := rejectProposal(session, p, reason); err != nil {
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
