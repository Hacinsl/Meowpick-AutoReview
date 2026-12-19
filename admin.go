package main

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Hacinsl/Meowpick-AutoReview/log"
	httputils "github.com/Hacinsl/httpUtils"
)

// Teacher 对应后端 dto.TeacherVO
type Teacher struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Title      string `json:"title"`
	Department string `json:"department"`
}

// ProposalCourse 对应后端 dto.ProposalCourseVO
type ProposalCourse struct {
	ID         string     `json:"id,omitempty"`
	Name       string     `json:"name"`
	Code       string     `json:"code"`
	Category   string     `json:"category"`
	Campuses   []string   `json:"campuses"`
	Department string     `json:"department"`
	Teachers   []*Teacher `json:"teachers"`
}

// Proposal 对应后端 dto.ProposalVO
// 后端 LikeVO 以内嵌方式序列化，like/likeCnt 直接位于提案对象顶层
type Proposal struct {
	ID           string          `json:"id"`
	UserID       string          `json:"userId"`
	Title        string          `json:"title"`
	Content      string          `json:"content"`
	Status       string          `json:"status"`
	Deleted      bool            `json:"deleted"`
	RejectReason string          `json:"rejectReason"`
	Like         bool            `json:"like"`
	LikeCnt      int64           `json:"likeCnt"`
	Course       *ProposalCourse `json:"course"`
	FinalCourse  *ProposalCourse `json:"finalCourse,omitempty"`
	ShowUsername bool            `json:"showUsername"`
	Contribution int64           `json:"contribution,omitempty"`
	CreatedAt    time.Time       `json:"createdAt"`
	UpdatedAt    time.Time       `json:"updatedAt"`
}

// ListPendingProposalsData 对应后端 dto.ListProposalResp 的 data 部分
type ListPendingProposalsData struct {
	Total     int64       `json:"total"`
	Proposals []*Proposal `json:"proposals"`
}

type pendingProposalsResponse struct {
	Code int                      `json:"code"`
	Msg  string                   `json:"msg"`
	Data ListPendingProposalsData `json:"data"`
}

// AdminSession 管理员会话信息
type AdminSession struct {
	Token  string
	UserID string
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

// getAdminSession 使用配置中的 API Key 登录换取管理员 JWT 与 userID
// POST /api/auth/token，请求体为 JSON
func getAdminSession() (*AdminSession, error) {
	if c == nil || strings.TrimSpace(c.MeowAPIBase) == "" {
		return nil, fmt.Errorf("admin session is not configured: meowAPIBase is empty")
	}
	apiKey := strings.TrimSpace(c.MeowAPIKey)
	if apiKey == "" {
		return nil, fmt.Errorf("admin session is not configured: meowAPIKey is empty")
	}
	apiBaseURL := strings.TrimRight(strings.TrimSpace(c.MeowAPIBase), "/")

	headers := map[string]string{
		"Content-Type": "application/json",
	}
	req := authTokenRequest{APIKey: apiKey}
	resp, err := httputils.PostJSON[authTokenResponse](
		apiBaseURL+"/api/auth/token", req, nil, &headers,
	)
	if err != nil {
		return nil, fmt.Errorf("request auth token: %w", err)
	}
	if resp.Code != 0 {
		return nil, fmt.Errorf("auth token api error code=%d msg=%s", resp.Code, resp.Msg)
	}

	token := strings.TrimSpace(resp.Data.AccessToken)
	if token == "" {
		return nil, fmt.Errorf("auth token response missing accessToken")
	}
	log.Info("Admin session acquired")
	return &AdminSession{
		Token:  token,
		UserID: strings.TrimSpace(resp.Data.UserID),
	}, nil
}

// pendingProposalPageSize 后端单页上限为 100，超过会被回退为 10
const pendingProposalPageSize = 100

// listPendingProposals 分页循环拉取全部待审核提案
// GET /api/proposal/pending?page=&pageSize=
func listPendingProposals(session *AdminSession) (*ListPendingProposalsData, error) {
	var (
		all   []*Proposal
		total int64
	)
	for page := int64(1); ; page++ {
		data, err := listPendingProposalsPage(session, page, pendingProposalPageSize)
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

// listPendingProposalsPage 获取单页待审核提案
func listPendingProposalsPage(session *AdminSession, page, pageSize int64) (*ListPendingProposalsData, error) {
	if session == nil || session.Token == "" {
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
		"Authorization": "Bearer " + session.Token,
	}
	if c == nil || strings.TrimSpace(c.MeowAPIBase) == "" {
		return nil, fmt.Errorf("meowAPIBase is not configured")
	}
	apiBaseURL := strings.TrimRight(strings.TrimSpace(c.MeowAPIBase), "/")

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
