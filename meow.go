package main

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/Hacinsl/Meowpick-AutoReview/log"
	httputils "github.com/Hacinsl/httpUtils"
)

// pendingProposalPageSize 后端单页上限为 100，超过会被回退为 10
const pendingProposalPageSize = 100

// MeowClient 封装 MeowPick 管理接口，负责换取管理员 JWT、拉取提案与审批操作。
type MeowClient struct {
	cfg    *Config
	token  string
	userID string
}

// NewMeowClient 创建 MeowPick 管理客户端。
func NewMeowClient(cfg *Config) *MeowClient {
	return &MeowClient{cfg: cfg}
}

// Token 返回当前管理员 JWT。
func (m *MeowClient) Token() string {
	if m == nil {
		return ""
	}
	return m.token
}

// UserID 返回当前管理员用户 ID。
func (m *MeowClient) UserID() string {
	if m == nil {
		return ""
	}
	return m.userID
}

// authTokenRequest 对应后端登录接口请求体（POST /api/auth/token）
type authTokenRequest struct {
	APIKey string `json:"apiKey"`
}

type authTokenData struct {
	UserID      string `json:"userId"`
	AccessToken string `json:"accessToken"`
	ExpiresIn   int64  `json:"expiresIn"`
}

type authTokenResponse struct {
	Code int           `json:"code"`
	Msg  string        `json:"msg"`
	Data authTokenData `json:"data"`
}

// Login 使用配置中的 API Key 登录换取管理员 JWT 与 userID
// POST /api/auth/token，请求体为 JSON
func (m *MeowClient) Login() error {
	if m == nil || m.cfg == nil || strings.TrimSpace(m.cfg.MeowAPIBase) == "" {
		return fmt.Errorf("admin session is not configured: meowAPIBase is empty")
	}
	apiKey := strings.TrimSpace(m.cfg.MeowAPIKey)
	if apiKey == "" {
		return fmt.Errorf("admin session is not configured: meowAPIKey is empty")
	}
	apiBaseURL := strings.TrimRight(strings.TrimSpace(m.cfg.MeowAPIBase), "/")

	headers := map[string]string{
		"Content-Type": "application/json",
	}
	req := authTokenRequest{APIKey: apiKey}
	resp, err := httputils.PostJSON[authTokenResponse](
		apiBaseURL+"/api/auth/token", req, nil, &headers,
	)
	if err != nil {
		return fmt.Errorf("request auth token: %w", err)
	}
	if resp.Code != 0 {
		return fmt.Errorf("auth token api error code=%d msg=%s", resp.Code, resp.Msg)
	}

	token := strings.TrimSpace(resp.Data.AccessToken)
	if token == "" {
		return fmt.Errorf("auth token response missing accessToken")
	}
	m.token = token
	m.userID = strings.TrimSpace(resp.Data.UserID)
	log.Info("Admin session acquired")
	return nil
}

type pendingProposalsResponse struct {
	Code int                      `json:"code"`
	Msg  string                   `json:"msg"`
	Data ListPendingProposalsData `json:"data"`
}

type proposalListResponse struct {
	Code int              `json:"code"`
	Msg  string           `json:"msg"`
	Data ProposalListData `json:"data"`
}

// ListPending 分页循环拉取全部待审核提案
// GET /api/proposal/pending?page=&pageSize=
func (m *MeowClient) ListPending() (*ListPendingProposalsData, error) {
	var (
		all   []*Proposal
		total int64
	)
	for page := int64(1); ; page++ {
		data, err := m.listPendingPage(page, pendingProposalPageSize)
		if err != nil {
			return nil, err
		}
		total = data.Total
		all = append(all, data.Proposals...)
		if len(data.Proposals) == 0 || int64(len(all)) >= total {
			break
		}
	}
	if all == nil {
		all = []*Proposal{}
	}
	return &ListPendingProposalsData{Total: total, Proposals: all}, nil
}

// listPendingPage 获取单页待审核提案
func (m *MeowClient) listPendingPage(page, pageSize int64) (*ListPendingProposalsData, error) {
	if m == nil || strings.TrimSpace(m.token) == "" {
		return nil, fmt.Errorf("admin session is empty")
	}
	if page < 1 {
		log.Warn("Invalid page %d, falling back to page 1", page)
		page = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		log.Warn("Invalid pageSize %d, falling back to %d", pageSize, 10)
		pageSize = 10
	}

	form := url.Values{
		"page":     {strconv.FormatInt(page, 10)},
		"pageSize": {strconv.FormatInt(pageSize, 10)},
	}
	headers := map[string]string{
		"Authorization": "Bearer " + m.token,
	}
	if m.cfg == nil || strings.TrimSpace(m.cfg.MeowAPIBase) == "" {
		return nil, fmt.Errorf("meowAPIBase is not configured")
	}
	apiBaseURL := strings.TrimRight(strings.TrimSpace(m.cfg.MeowAPIBase), "/")

	resp, err := httputils.Get[pendingProposalsResponse](
		apiBaseURL+"/api/proposal/pending", &form, nil, &headers,
	)
	if err != nil {
		return nil, fmt.Errorf("request pending proposals: %w", err)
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

// ListByStatus 按状态分页查询提案（只读接口 GET /api/proposal/list）。
// 管理员可以按 status 筛选 approved、rejected 等状态。
func (m *MeowClient) ListByStatus(status string, page, pageSize int64) (*ProposalListData, error) {
	if m == nil || strings.TrimSpace(m.token) == "" {
		return nil, fmt.Errorf("admin session is empty")
	}
	if m.cfg == nil || strings.TrimSpace(m.cfg.MeowAPIBase) == "" {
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
		"Authorization": "Bearer " + m.token,
	}
	apiBaseURL := strings.TrimRight(strings.TrimSpace(m.cfg.MeowAPIBase), "/")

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

// Approve 调用后端审批接口，将通过审核的提案置为 approved。
// 请求会携带 p.Course 作为 finalCourse，从而保留审核自动修正后的课程信息。
func (m *MeowClient) Approve(p *Proposal) error {
	if m == nil || strings.TrimSpace(m.token) == "" {
		return fmt.Errorf("admin session is empty")
	}
	if p == nil {
		return fmt.Errorf("approve proposal: proposal is nil")
	}
	if strings.TrimSpace(p.ID) == "" {
		return fmt.Errorf("approve proposal: proposal id is empty")
	}
	if m.cfg == nil || strings.TrimSpace(m.cfg.MeowAPIBase) == "" {
		return fmt.Errorf("meowAPIBase is not configured")
	}
	apiBaseURL := strings.TrimRight(strings.TrimSpace(m.cfg.MeowAPIBase), "/")
	apiURL := apiBaseURL + "/api/proposal/" + url.PathEscape(p.ID) + "/approve"
	headers := map[string]string{
		"Authorization": "Bearer " + m.token,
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

// Reject 调用后端拒绝接口，将提案置为 rejected 并写入拒绝原因。
func (m *MeowClient) Reject(p *Proposal, reason string) error {
	if m == nil || strings.TrimSpace(m.token) == "" {
		return fmt.Errorf("admin session is empty")
	}
	if p == nil {
		return fmt.Errorf("reject proposal: proposal is nil")
	}
	if strings.TrimSpace(p.ID) == "" {
		return fmt.Errorf("reject proposal: proposal id is empty")
	}
	if m.cfg == nil || strings.TrimSpace(m.cfg.MeowAPIBase) == "" {
		return fmt.Errorf("meowAPIBase is not configured")
	}
	apiBaseURL := strings.TrimRight(strings.TrimSpace(m.cfg.MeowAPIBase), "/")
	apiURL := apiBaseURL + "/api/proposal/" + url.PathEscape(p.ID) + "/reject"
	headers := map[string]string{
		"Authorization": "Bearer " + m.token,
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
