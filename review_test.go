package main

import (
	"strings"
	"testing"

	"github.com/Hacinsl/Meowpick-AutoReview/log"
)

// 真实集成测试：会真实访问教务系统，并在匹配到新增教师时调用大模型联网查询职称。
// 所需字段 dsAPIKey、dsAPIBase、uuid、ssoServerAPIBase 从 config.json 读取，
// 配置为空时可用环境变量 DEEPSEEK_API_KEY / DEEPSEEK_API_BASE / BYYT_UUID / BYYT_SSO_BASE 补齐。
// 这些测试会产生费用，测试较短时可用 go test -short 跳过。
func reviewProposalRealConfig(t *testing.T) *Config {
	t.Helper()
	conf := realTestConfig(t)
	if strings.TrimSpace(conf.DsAPIKey) == "" {
		t.Skip("set dsAPIKey in config.json to run real review tests")
	}
	if strings.TrimSpace(conf.Uuid) == "" || strings.TrimSpace(conf.SsoServerAPIBase) == "" {
		t.Skip("set uuid and ssoServerAPIBase in config.json to run real review tests")
	}
	return conf
}

// newTestReviewer 根据真实配置创建审核器。
func newTestReviewer(t *testing.T, conf *Config) *Reviewer {
	t.Helper()
	return NewReviewer(NewLessonRepo(conf), NewTeacherTitleService(conf))
}

// TestReviewProposalReal 测试真实提案审核结果
func TestReviewProposalReal(t *testing.T) {
	conf := reviewProposalRealConfig(t)
	reviewer := newTestReviewer(t, conf)
	debug := true
	log.EnableDebug = &debug

	cases := []struct {
		name       string
		proposal   *Proposal
		wantPassed bool
	}{
		// 无教师职称
		{
			name: "提案1 - 正确",
			proposal: &Proposal{
				ID:    "test-proposal-estu1702",
				Title: "地球生命起源和演化",
				Course: &ProposalCourse{
					Name:       "地球生命起源和演化",
					Code:       "ESTU1702",
					Category:   "通识教育课程",
					Department: "河口海岸科学研究院办公室",
					Campuses:   []string{"普陀校区"},
					Teachers: []*Teacher{
						{Name: "何利军"},
					},
				},
			},
			wantPassed: true,
		},
		// 课程代码错误，但可修正
		{
			name: "提案2 - 正确",
			proposal: &Proposal{
				ID:    "test-proposal-chin3101",
				Title: "外国文学史（一）",
				Course: &ProposalCourse{
					Name:       "外国文学史（一）",
					Code:       "CHIN3101.04",
					Category:   "专业必修",
					Department: "中国语言文学系",
					Campuses:   []string{"闵行校区"},
					Teachers: []*Teacher{
						{Name: "田洪敏", ID: "0"},
					},
				},
			},
			wantPassed: true,
		},
		// 教师信息错误
		{
			name: "提案3 - 错误",
			proposal: &Proposal{
				ID:    "test-proposal-marx1008",
				Title: "思想文化素养",
				Course: &ProposalCourse{
					Name:       "思想文化素养",
					Code:       "MARX1008",
					Category:   "思政类",
					Department: "马克思主义学院",
					Campuses:   []string{"闵行校区"},
					Teachers: []*Teacher{
						{Name: "方金奇"},
						{Name: "张艳新", Title: "讲师"},
						{Name: "胡艳红"},
					},
				},
			},
			wantPassed: false,
		},
		// 课程代码错误，课程类别错误，但可修正
		{
			name: "提案4 - 正确",
			proposal: &Proposal{
				ID:    "test-proposal-stat2503",
				Title: "数理统计",
				Course: &ProposalCourse{
					Name:       "数理统计",
					Code:       "STAT2503.03",
					Category:   "专业必修",
					Department: "统计学院",
					Campuses:   []string{"普陀校区"},
					Teachers: []*Teacher{
						{Name: "张心雨", Title: "准聘副教授"},
					},
				},
			},
			wantPassed: true,
		},
		// 课程代码错误，课程类别错误，教师职称未填写，但可修正
		{
			name: "提案5 - 正确",
			proposal: &Proposal{
				ID:    "test-proposal-stat2403",
				Title: "运筹学",
				Course: &ProposalCourse{
					Name:       "运筹学",
					Code:       "STAT2403.01",
					Category:   "专业选修",
					Department: "统计学院",
					Campuses:   []string{"普陀校区"},
					Teachers: []*Teacher{
						{Name: "王天翔"},
					},
				},
			},
			wantPassed: true,
		},
		// 开课院系错误，但可修正
		{
			name: "提案6 - 正确",
			proposal: &Proposal{
				ID:    "test-proposal-edua4804",
				Title: "西方教育传统与现代变革",
				Course: &ProposalCourse{
					Name:       "西方教育传统与现代变革",
					Code:       "EDUA4804",
					Category:   "教师教育选修",
					Department: "教育学系",
					Campuses:   []string{"闵行校区"},
					Teachers: []*Teacher{
						{Name: "陈锋", Title: "副教授"},
					},
				},
			},
			wantPassed: true,
		},
		// 课程类型错误，但可修正
		{
			name: "提案7 - 正确",
			proposal: &Proposal{
				ID:    "test-proposal-econ1704",
				Title: "博弈与策略",
				Course: &ProposalCourse{
					Name:       "博弈与策略",
					Code:       "ECON1704",
					Category:   "通识教育课程",
					Department: "经济与管理学院",
					Campuses:   []string{"普陀校区"},
					Teachers: []*Teacher{
						{Name: "龚冰琳", Title: "研究员"},
					},
				},
			},
			wantPassed: true,
		},
		// 课程代码与课程名称不对应，且开课院系错误，不可修正
		{
			name: "提案8 - 错误",
			proposal: &Proposal{
				ID:    "test-proposal-biol1701",
				Title: "大学日语I",
				Course: &ProposalCourse{
					Name:       "大学日语I",
					Code:       "BIOL1701",
					Category:   "学科基础课",
					Department: "经济与管理学院",
					Campuses:   []string{"普陀校区"},
					Teachers: []*Teacher{
						{Name: "聂丹", Title: "副教授"},
					},
				},
			},
			wantPassed: false,
		},
		// 课程代码与课程名称不对应，不可修正
		{
			name: "提案9 - 错误",
			proposal: &Proposal{
				ID:    "test-proposal-math1611",
				Title: "区域国别学",
				Course: &ProposalCourse{
					Name:       "区域国别学",
					Code:       "MATH1611",
					Category:   "专业任意选修",
					Department: "外语学院",
					Campuses:   []string{"闵行校区"},
					Teachers: []*Teacher{
						{Name: "陈晓晨", Title: "教授"},
					},
				},
			},
			wantPassed: false,
		},
		// 课程代码对应的是另一门课，且教师无法核实，不可修正
		{
			name: "提案10 - 错误",
			proposal: &Proposal{
				ID:    "test-proposal-se2218",
				Title: "现代软件工程",
				Course: &ProposalCourse{
					Name:       "现代软件工程",
					Code:       "SE2218",
					Category:   "选修",
					Department: "软件工程学院",
					Campuses:   []string{"普陀校区"},
					Teachers: []*Teacher{
						{Name: "刘永萍", Title: "教授"},
					},
				},
			},
			wantPassed: false,
		},
		// 课程类别错误，可修正，并回填教师职称
		{
			name: "提案11 - 正确",
			proposal: &Proposal{
				ID:    "test-proposal-sflk1359",
				Title: "区域国别研究理论与实务",
				Course: &ProposalCourse{
					Name:       "区域国别研究理论与实务",
					Code:       "SFLK1359",
					Category:   "专业任意选修",
					Department: "外语学院",
					Campuses:   []string{"闵行校区"},
					Teachers: []*Teacher{
						{Name: "王婀娜"},
					},
				},
			},
			wantPassed: true,
		},
		// 开课院系错误，可修正，并更正教师职称
		{
			name: "提案12 - 正确",
			proposal: &Proposal{
				ID:    "test-proposal-chin2102",
				Title: "《史记》导读",
				Course: &ProposalCourse{
					Name:       "《史记》导读",
					Code:       "CHIN2102",
					Category:   "专业必修",
					Department: "汉语言系",
					Campuses:   []string{"闵行校区"},
					Teachers: []*Teacher{
						{Name: "张文", Title: "教授"},
					},
				},
			},
			wantPassed: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proposal := tc.proposal
			result, err := reviewer.Review(proposal)
			if err != nil {
				t.Fatalf("reviewer.Review error: %v", err)
			}
			passed, reason := result.Passed, result.Reason

			if tc.wantPassed {
				if !passed {
					t.Fatalf("× 提案应通过审核，实际未通过，原因：%s", reason)
				}
				t.Logf("√ 提案通过；自动修正后的课程信息：名称=%q 代码=%q 类别=%q 院系=%q 校区=%v",
					proposal.Course.Name, proposal.Course.Code, proposal.Course.Category,
					proposal.Course.Department, proposal.Course.Campuses)
				for _, teacher := range proposal.Course.Teachers {
					if teacher == nil {
						continue
					}
					t.Logf("教师 %q 回填职称：%q", teacher.Name, teacher.Title)
				}
				return
			}

			if passed {
				t.Fatalf("× 提案应审核不通过，实际通过了；修正后的课程信息：名称=%q 代码=%q 类别=%q 院系=%q 校区=%v",
					proposal.Course.Name, proposal.Course.Code, proposal.Course.Category,
					proposal.Course.Department, proposal.Course.Campuses)
			}
			if strings.TrimSpace(reason) == "" {
				t.Fatalf("提案未通过时应返回拒绝原因")
			}
			t.Logf("√ 提案未通过，原因：%s", reason)
		})
	}
}

// TestNormalizeCourseCode 校验课程代码去班级编号的机械修正，不访问网络。
func TestNormalizeCourseCode(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"STAT2503.03", "STAT2503"},
		{"DATA1201.02", "DATA1201"},
		{"CHIN3101.4", "CHIN3101"},
		{" STAT2503.03 ", "STAT2503"},
		{"ESTU1702", "ESTU1702"},
		{"", ""},
		{"STAT2503.", "STAT2503."},
		{"STAT2503.abc", "STAT2503.abc"},
		{"CS.101", "CS.101"},
		{"2503.03", "2503.03"},
	}
	for _, tc := range cases {
		if got := normalizeCourseCode(tc.in); got != tc.want {
			t.Errorf("normalizeCourseCode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
