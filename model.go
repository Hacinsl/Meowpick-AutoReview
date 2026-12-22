package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/Hacinsl/Meowpick-AutoReview/log"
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

// ProposalListData 对应后端分页提案列表的 data 部分
type ProposalListData struct {
	Total     int64       `json:"total"`
	Proposals []*Proposal `json:"proposals"`
}

// ListPendingProposalsData 对应后端 dto.ListProposalResp 的 data 部分
type ListPendingProposalsData = ProposalListData

// NormalizeCode 机械修正课程代码：去掉末尾的班级编号后缀（如 STAT2503.03 -> STAT2503）。
// 仅在课程代码确实发生变化时写回，返回修改前的去空白代码与修改后的代码。
func (c *ProposalCourse) NormalizeCode() (oldCode, newCode string, changed bool) {
	if c == nil {
		return "", "", false
	}
	oldCode = strings.TrimSpace(c.Code)
	newCode = normalizeCourseCode(oldCode)
	if newCode == oldCode {
		return oldCode, oldCode, false
	}
	c.Code = newCode
	return oldCode, newCode, true
}

// CleanTeacherNames 清洗提案中教师姓名里误写的职称后缀。
// 姓名本身没有变化时不改动教师对象。
func (p *Proposal) CleanTeacherNames(cleaner *TeacherTitleService) error {
	if p == nil || p.Course == nil {
		return nil
	}
	for _, t := range p.Course.Teachers {
		if t == nil {
			continue
		}
		rawName := strings.TrimSpace(t.Name)
		clean, title, err := cleaner.CleanName(rawName)
		if err != nil {
			return fmt.Errorf("clean teacher name %q: %w", rawName, err)
		}
		if clean != rawName {
			log.Warn("Cleaned teacher name with title suffix: %q -> %q (title %q)", rawName, clean, title)
			t.Name = clean
		}
	}
	return nil
}

// describeProposalTeachers 拼接提案教师的姓名与职称，用于日志
func describeProposalTeachers(teachers []*Teacher) string {
	parts := make([]string, 0, len(teachers))
	for _, t := range teachers {
		if t == nil {
			continue
		}
		id := strings.TrimSpace(t.ID)
		name := strings.TrimSpace(t.Name)
		title := strings.TrimSpace(t.Title)
		if id == "" && name == "" && title == "" {
			continue
		}
		details := make([]string, 0, 2)
		if id != "" {
			details = append(details, "id="+id)
		}
		if title != "" {
			details = append(details, "title="+title)
		}
		if len(details) == 0 {
			parts = append(parts, name)
			continue
		}
		parts = append(parts, fmt.Sprintf("%s(%s)", name, strings.Join(details, ", ")))
	}
	return strings.Join(parts, ", ")
}
