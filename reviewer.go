package main

import (
	"fmt"
	"strings"

	"github.com/Hacinsl/Meowpick-AutoReview/log"
	byytapi "github.com/Hacinsl/byytAPI"
)

const (
	// strictSearchSemesterCount 严格匹配阶段优先搜索的最近学期数
	strictSearchSemesterCount = 2
	// widenedSearchSemesterCount 最近 strictSearchSemesterCount 个学期内没有严格匹配时，扩大到搜索的学期数
	widenedSearchSemesterCount = 4
)

// ReviewOptions 控制审核流程的学期范围与名称相似度阈值。
type ReviewOptions struct {
	StrictSemesters         int
	WidenedSemesters        int
	NameSimilarityThreshold float64
}

// ReviewResult 表示单条提案的审核结论。
type ReviewResult struct {
	Passed bool
	Reason string
}

// Reviewer 负责单条提案的审核、自动修正与拒绝原因诊断。
type Reviewer struct {
	lessons *LessonRepo
	titles  *TeacherTitleService
	opts    ReviewOptions
}

// NewReviewer 创建提案审核器。
func NewReviewer(lessons *LessonRepo, titles *TeacherTitleService) *Reviewer {
	return &Reviewer{
		lessons: lessons,
		titles:  titles,
		opts: ReviewOptions{
			StrictSemesters:         strictSearchSemesterCount,
			WidenedSemesters:        widenedSearchSemesterCount,
			NameSimilarityThreshold: 0.8,
		},
	}
}

// Review 调用 byyt 查课接口验证提案中的课程信息。
// 按课程代码 + 开课部门在最近两个学期的教学班里搜索并做严格匹配，没有严格匹配时扩大到最近四个学期，
// 再按上课校区筛选；搜不到视为拒绝。
// 找到后比对课程名称、课程类型与教师姓名，全部一致才返回通过；
// 教师姓名一致时，若提案中的教师缺少教师 ID（新增教师），会查询其职称并回填到提案。
// 若未直接通过，会尝试自动修正提案中的课程信息（就地修改 p.Course）：
//  1. 课程代码、开课院系、教师匹配且课程名称相似度大于 80% 时，修正课程名称；
//  2. 课程名称、开课院系、教师匹配但课程代码错误时，修正课程代码；
//  3. 上述信息正确或被修正正确后，课程类型不匹配时直接修正课程类型；
//  4. 课程代码、课程名称、教师匹配但开课院系错误时，忽略开课院系重新搜索并修正开课院系。
//
// 返回值：
//   - Passed 为 true 表示审核通过；
//   - Passed 为 false 且 err 为 nil 时，Reason 为对应拒绝分支的具体原因；
//   - error 仅表示初始化或调用过程中的错误，程序自身调用失败不会被视为提案不通过。
func (r *Reviewer) Review(p *Proposal) (ReviewResult, error) {
	if p == nil || p.Course == nil {
		return ReviewResult{}, fmt.Errorf("proposal or proposal course is nil")
	}

	course := p.Course
	// 部分提案会把职称写进教师姓名（如「袁龙图讲师」），先接入大模型单轮对话清洗职称后缀再参与匹配
	if err := p.CleanTeacherNames(r.titles); err != nil {
		return ReviewResult{}, err
	}
	code := strings.TrimSpace(course.Code)
	department := strings.TrimSpace(course.Department)
	log.Info("Reviewing proposal %s: course %q, code %s, department %s, category %s, 教师[%s]",
		p.ID, strings.TrimSpace(course.Name), code, department, strings.TrimSpace(course.Category), describeProposalTeachers(course.Teachers))

	wantedCampuses := make([]string, 0, len(course.Campuses))
	for _, campus := range course.Campuses {
		if campus = strings.TrimSpace(campus); campus != "" {
			wantedCampuses = append(wantedCampuses, campus)
		}
	}

	// 部分提案会把班级编号写进课程代码（如 STAT2503.03），先机械去掉末尾的班级编号
	if oldCode, newCode, changed := course.NormalizeCode(); changed {
		log.Warn("Auto-corrected course code: %q -> %q", oldCode, newCode)
		code = newCode
	}

	// 先在最近 strictSearchSemesterCount 个学期内搜索教学班并严格匹配；
	// 提案中的开课院系可能填错（接口遇到未知院系名会直接报错），此时退化为不限开课院系搜索，
	// 交给后续自动修正分支处理
	lessons, err := r.lessons.SearchWithDepartmentFallback(code, department, r.opts.StrictSemesters)
	if err != nil {
		return ReviewResult{}, err
	}

	// 优先匹配课程代码、开课部门、上课校区都一致的教学班
	candidates := filterLessonsByCourse(lessons, code, department, wantedCampuses)
	log.Debug("Proposal %s filtered %d candidate lesson(s) by code %q, department %q, campuses %v: %s",
		p.ID, len(candidates), code, department, wantedCampuses, describeLessons(candidates, 10))

	matchedLesson, err := r.strictMatchLesson(p.ID, course, candidates)
	if err != nil {
		return ReviewResult{}, err
	}
	if matchedLesson != nil {
		log.Info("Proposal %s passed review: matched lesson %q (category %s)",
			p.ID, strings.TrimSpace(matchedLesson.Course.NameZh), strings.TrimSpace(matchedLesson.CourseType.NameZh))
		return ReviewResult{Passed: true}, nil
	}

	// 最近 strictSearchSemesterCount 个学期内没有严格匹配的教学班，扩大到
	// widenedSearchSemesterCount 个学期重新搜索，再尝试严格匹配
	log.Info("Proposal %s has no strict match in latest %d semester(s), widening search to %d semester(s)",
		p.ID, r.opts.StrictSemesters, r.opts.WidenedSemesters)
	lessons, err = r.lessons.SearchWithDepartmentFallback(code, department, r.opts.WidenedSemesters)
	if err != nil {
		return ReviewResult{}, err
	}
	candidates = filterLessonsByCourse(lessons, code, department, wantedCampuses)
	log.Debug("Proposal %s filtered %d candidate lesson(s) in latest %d semester(s) by code %q, department %q, campuses %v: %s",
		p.ID, len(candidates), r.opts.WidenedSemesters, code, department, wantedCampuses, describeLessons(candidates, 10))

	matchedLesson, err = r.strictMatchLesson(p.ID, course, candidates)
	if err != nil {
		return ReviewResult{}, err
	}
	if matchedLesson != nil {
		log.Info("Proposal %s passed review: matched lesson %q (category %s) in latest %d semester(s)",
			p.ID, strings.TrimSpace(matchedLesson.Course.NameZh), strings.TrimSpace(matchedLesson.CourseType.NameZh), r.opts.WidenedSemesters)
		return ReviewResult{Passed: true}, nil
	}

	// 严格匹配未通过（包括候选教学班为空的情况），仍尝试自动修正
	// 课程名称、课程代码或课程类型，避免过早拒绝可修正的提案
	log.Info("Proposal %s did not strictly match any lesson, trying auto-correction", p.ID)
	ok, reason, err := r.autoCorrect(course, lessons, candidates, wantedCampuses)
	if err != nil {
		return ReviewResult{}, err
	}
	if ok {
		log.Info("Proposal %s passed review after auto-correction: course %q, code %s, category %s",
			p.ID, strings.TrimSpace(course.Name), strings.TrimSpace(course.Code), strings.TrimSpace(course.Category))
		return ReviewResult{Passed: true}, nil
	}
	log.Info("Proposal %s rejected: %s", p.ID, reason)
	return ReviewResult{Passed: false, Reason: reason}, nil
}

// strictMatchLesson 在候选教学班中查找课程名称、课程类型与任课教师姓名集合均与提案完全一致的教学班。
// 未找到时返回 (nil, nil)；error 仅表示教师职称查询等调用过程中的错误。
func (r *Reviewer) strictMatchLesson(proposalID string, course *ProposalCourse, candidates []byytapi.LessonSearchItem) (*byytapi.LessonSearchItem, error) {
	name := strings.TrimSpace(course.Name)
	category := strings.TrimSpace(course.Category)
	for i := range candidates {
		lesson := candidates[i]
		if strings.TrimSpace(lesson.Course.NameZh) != name {
			log.Debug("Proposal %s skipped candidate %s: name %q != %q",
				proposalID, strings.TrimSpace(lesson.Course.Code), strings.TrimSpace(lesson.Course.NameZh), name)
			continue
		}
		if strings.TrimSpace(lesson.CourseType.NameZh) != category {
			log.Debug("Proposal %s skipped candidate %s: category %q != %q",
				proposalID, strings.TrimSpace(lesson.Course.Code), strings.TrimSpace(lesson.CourseType.NameZh), category)
			continue
		}
		matched, err := r.matchTeachers(course.Teachers, lesson)
		if err != nil {
			return nil, err
		}
		if !matched {
			log.Debug("Proposal %s skipped candidate %s: teachers %q != %v",
				proposalID, strings.TrimSpace(lesson.Course.Code), lessonTeacherNamesSlice(lesson), proposalTeacherNames(course.Teachers))
			continue
		}
		return &lesson, nil
	}
	return nil, nil
}

// matchTeachers 校验提案教师与教务系统教学班教师是否匹配。
// 教师姓名集合必须完全相同；提案中带有教师 ID 的已有教师直接通过，
// 缺少教师 ID 的新增教师会联网查询职称并回填到提案。
// error 仅表示查询职称过程中的调用错误，调用方需向上传递。
func (r *Reviewer) matchTeachers(teachers []*Teacher, lesson byytapi.LessonSearchItem) (bool, error) {
	if !teacherNameSetsMatch(teachers, lesson) {
		return false, nil
	}

	valid := make([]*Teacher, 0, len(teachers))
	for _, t := range teachers {
		if t == nil {
			continue
		}
		if strings.TrimSpace(t.Name) == "" {
			continue
		}
		valid = append(valid, t)
	}

	// 姓名完全一致后，为缺少教师 ID 的新增教师查询职称，全部成功后再统一回填
	titles := make(map[*Teacher]string)
	nameTitles := make(map[string]string)
	for _, t := range valid {
		if strings.TrimSpace(t.ID) != "" {
			continue
		}
		name := strings.TrimSpace(t.Name)
		if title, ok := nameTitles[name]; ok {
			titles[t] = title
			continue
		}
		title, err := r.titles.ResolveTitle(name, lesson.Course.NameZh, lesson.OpenDepartment.NameZh)
		if err != nil {
			return false, fmt.Errorf("get teacher title for %q: %w", name, err)
		}
		if strings.TrimSpace(title) == "" {
			log.Warn("Teacher %q has no title filled in proposal", name)
		} else {
			log.Info("Filled title for teacher %q: %s", name, title)
		}
		nameTitles[name] = title
		titles[t] = title
	}
	for t, title := range titles {
		t.Title = title
	}
	return true, nil
}

// teacherNameSetsMatch 判断提案教师姓名集合与教学班教师姓名集合是否完全相同（不查询职称）
func teacherNameSetsMatch(teachers []*Teacher, lesson byytapi.LessonSearchItem) bool {
	sysNames := lessonTeacherNames(lesson)
	nameSet := make(map[string]struct{}, len(teachers))
	for _, t := range teachers {
		if t == nil {
			continue
		}
		name := strings.TrimSpace(t.Name)
		if name == "" {
			continue
		}
		nameSet[name] = struct{}{}
	}
	if len(nameSet) != len(sysNames) {
		return false
	}
	for name := range nameSet {
		if _, ok := sysNames[name]; !ok {
			return false
		}
	}
	return true
}
