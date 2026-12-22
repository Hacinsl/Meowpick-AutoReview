package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/Hacinsl/Meowpick-AutoReview/log"
	byytapi "github.com/Hacinsl/byytAPI"
	"github.com/google/uuid"
)

// LessonRepo 封装 byyt 教务客户端与教学班检索。
type LessonRepo struct {
	cfg    *Config
	mu     sync.Mutex
	client *byytapi.Client
}

// NewLessonRepo 创建教务教学班仓库，本身不初始化底层客户端；
// 可通过 Init 提前加载，否则在首次 Search 时懒加载。
func NewLessonRepo(cfg *Config) *LessonRepo {
	return &LessonRepo{cfg: cfg}
}

// Init 提前初始化 byyt 客户端；未调用时首次 Search 会自行初始化。
func (r *LessonRepo) Init() error {
	_, err := r.initClient()
	return err
}

func (r *LessonRepo) initClient() (*byytapi.Client, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.client != nil {
		return r.client, nil
	}
	if r.cfg == nil {
		return nil, fmt.Errorf("byyt client is not configured: config is nil")
	}

	rawUUID := strings.TrimSpace(r.cfg.Uuid)
	base := strings.TrimSpace(r.cfg.SsoServerAPIBase)
	if rawUUID == "" || base == "" {
		return nil, fmt.Errorf("byyt client is not configured: uuid and ssoServerAPIBase are required")
	}
	u, err := uuid.Parse(rawUUID)
	if err != nil {
		return nil, fmt.Errorf("parse uuid: %w", err)
	}
	client, err := byytapi.NewFromURL(u, base)
	if err != nil {
		return nil, fmt.Errorf("create byyt client: %w", err)
	}
	r.client = client
	log.Info("Initialized byyt client")
	return r.client, nil
}

// Search 在最近 semesterCount 个学期内按课程代码或名称关键词 + 开课部门分页搜索教学班；
// department 为空字符串时不限制开课部门
func (r *LessonRepo) Search(keyword, department string, semesterCount int) ([]byytapi.LessonSearchItem, error) {
	client, err := r.initClient()
	if err != nil {
		return nil, err
	}
	semesters, err := latestSemesters(client, semesterCount)
	if err != nil {
		return nil, err
	}
	return searchLessonsInSemesters(client, keyword, department, semesters)
}

// SearchWithDepartmentFallback 在最近 semesterCount 个学期内按课程代码或名称关键词搜索教学班；
// 提案中的开课院系可能填错（接口遇到未知院系名会直接报错），带院系搜索失败时退化为不限开课院系搜索，
// 交给后续自动修正分支处理
func (r *LessonRepo) SearchWithDepartmentFallback(keyword, department string, semesterCount int) ([]byytapi.LessonSearchItem, error) {
	lessons, err := r.Search(keyword, department, semesterCount)
	if err == nil {
		return lessons, nil
	}
	if strings.TrimSpace(department) == "" {
		return nil, err
	}
	log.Warn("Lesson search with department %q failed: %v, retrying without department filter", department, err)
	return r.Search(keyword, "", semesterCount)
}

// normalizeCourseCode 机械修正课程代码：去掉末尾的班级编号后缀（如 STAT2503.03 -> STAT2503）。
// 仅当最后一个「.」后的部分为 1~3 位纯数字，且前缀同时含字母和数字时才去掉，避免误伤本身带点的代码。
func normalizeCourseCode(code string) string {
	code = strings.TrimSpace(code)
	dot := strings.LastIndex(code, ".")
	if dot <= 0 {
		return code
	}
	prefix := code[:dot]
	suffix := code[dot+1:]
	if len(suffix) < 1 || len(suffix) > 3 || len(prefix) < 2 {
		return code
	}
	for _, r := range suffix {
		if r < '0' || r > '9' {
			return code
		}
	}
	hasLetter, hasDigit := false, false
	for _, r := range prefix {
		switch {
		case unicode.IsLetter(r):
			hasLetter = true
		case unicode.IsDigit(r):
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		return code
	}
	return prefix
}

// latestSemesters 从教务系统选课查询页的学期下拉选项中取最新的 n 个学期，按从新到旧排列
func latestSemesters(client *byytapi.Client, n int) ([]string, error) {
	opts, err := client.DynamicOptions()
	if err != nil {
		return nil, fmt.Errorf("get dynamic options: %w", err)
	}
	return pickLatestSemesters(opts.Semesters(), n), nil
}

// pickLatestSemesters 从「学期名称 -> 接口 ID」的选项表中选出最新的 n 个学期，按从新到旧排列。
// 学期名称形如「2027春」，同一学年内的先后为春、夏、秋、冬。
func pickLatestSemesters(options map[string]string, n int) []string {
	semesters := make([]string, 0, len(options))
	for name := range options {
		semesters = append(semesters, name)
	}
	sort.Slice(semesters, func(i, j int) bool {
		if oi, oj := semesterOrder(semesters[i]), semesterOrder(semesters[j]); oi != oj {
			return oi > oj
		}
		return semesters[i] > semesters[j]
	})
	if len(semesters) > n {
		semesters = semesters[:n]
	}
	return semesters
}

// semesterOrder 把形如「2027春」的学期名称换算成可比较的序数，无法解析时返回 0
func semesterOrder(name string) int {
	runes := []rune(strings.TrimSpace(name))
	if len(runes) < 2 {
		return 0
	}
	year, err := strconv.Atoi(string(runes[:len(runes)-1]))
	if err != nil {
		return 0
	}
	season, ok := map[rune]int{'春': 0, '夏': 1, '秋': 2, '冬': 3}[runes[len(runes)-1]]
	if !ok {
		return 0
	}
	return year*4 + season
}

// searchLessonsInSemesters 在给定学期内按课程代码或名称关键词 + 开课部门分页搜索所有教学班
func searchLessonsInSemesters(client *byytapi.Client, keyword, department string, semesters []string) ([]byytapi.LessonSearchItem, error) {
	log.Debug("Searching lessons: keyword=%q, department=%q, semesters=%v", keyword, department, semesters)

	var lessons []byytapi.LessonSearchItem
	for page := 1; ; page++ {
		opts := []byytapi.Option{
			byytapi.WithCourseCodeOrName(keyword),
			byytapi.WithPage(page, 100),
		}
		if department != "" {
			opts = append(opts, byytapi.WithOpenDepartment(department))
		}
		if len(semesters) > 0 {
			opts = append(opts, byytapi.WithSemester(semesters...))
		}
		resp, err := client.LessonSearch(opts...)
		if err != nil {
			return nil, fmt.Errorf("lesson search failed: %w", err)
		}
		lessons = append(lessons, resp.Data...)
		if resp.Page.TotalPages <= page || len(resp.Data) == 0 {
			break
		}
	}
	log.Debug("Lesson search completed: keyword=%q, department=%q, semesters=%v, got %d lesson(s): %s",
		keyword, department, semesters, len(lessons), describeLessons(lessons, 10))
	return lessons, nil
}

// describeLesson 拼接单个教学班的关键字段，用于 debug 日志
func describeLesson(lesson byytapi.LessonSearchItem) string {
	return fmt.Sprintf("%s %s @%s (%s) 教师[%s]",
		strings.TrimSpace(lesson.Course.Code), strings.TrimSpace(lesson.Course.NameZh),
		strings.TrimSpace(lesson.OpenDepartment.NameZh), strings.TrimSpace(lesson.CourseType.NameZh),
		strings.Join(lessonTeacherNamesSlice(lesson), ","))
}

// describeLessons 拼接至多 max 条教学班描述，超出部分以省略说明替代，用于 debug 日志
func describeLessons(lessons []byytapi.LessonSearchItem, max int) string {
	if len(lessons) == 0 {
		return "无"
	}
	limit := len(lessons)
	if limit > max {
		limit = max
	}
	parts := make([]string, 0, limit)
	for _, lesson := range lessons[:limit] {
		parts = append(parts, describeLesson(lesson))
	}
	text := strings.Join(parts, "; ")
	if len(lessons) > limit {
		text += fmt.Sprintf("; ...（其余 %d 条省略）", len(lessons)-limit)
	}
	return text
}

// lessonTeacherNamesSlice 提取教学班教师姓名列表（保留顺序，不查询职称）
func lessonTeacherNamesSlice(lesson byytapi.LessonSearchItem) []string {
	names := make([]string, 0, len(lesson.TeacherAssignmentList))
	for _, assignment := range lesson.TeacherAssignmentList {
		if name := strings.TrimSpace(assignment.Person.NameZh); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// filterLessonsByCourse 过滤出课程代码、开课部门、上课校区都匹配的教学班
func filterLessonsByCourse(lessons []byytapi.LessonSearchItem, code, department string, campuses []string) []byytapi.LessonSearchItem {
	var candidates []byytapi.LessonSearchItem
	for _, lesson := range lessons {
		if !strings.EqualFold(strings.TrimSpace(lesson.Course.Code), code) {
			continue
		}
		if strings.TrimSpace(lesson.OpenDepartment.NameZh) != department {
			continue
		}
		if !lessonHasCampus(lesson, campuses) {
			continue
		}
		candidates = append(candidates, lesson)
	}
	return candidates
}

// filterLessonsByCodeAndDepartment 过滤出课程代码和开课部门匹配的教学班（不限制校区）
func filterLessonsByCodeAndDepartment(lessons []byytapi.LessonSearchItem, code, department string) []byytapi.LessonSearchItem {
	var matched []byytapi.LessonSearchItem
	for _, lesson := range lessons {
		if !strings.EqualFold(strings.TrimSpace(lesson.Course.Code), code) {
			continue
		}
		if strings.TrimSpace(lesson.OpenDepartment.NameZh) != department {
			continue
		}
		matched = append(matched, lesson)
	}
	return matched
}

// lessonHasCampus 判断教学班的排课文本中是否出现目标校区之一
func lessonHasCampus(lesson byytapi.LessonSearchItem, campuses []string) bool {
	texts := []string{
		lesson.ScheduleText.DateTimePlaceText.TextZh,
		lesson.ScheduleText.DateTimePlacePersonText.TextZh,
		lesson.ScheduleText.DateTimePlaceText.Text,
		lesson.ScheduleText.DateTimePlacePersonText.Text,
	}
	for _, campus := range campuses {
		for _, text := range texts {
			if strings.Contains(text, campus) {
				return true
			}
		}
	}
	return false
}

// lessonCourseNames 提取教学班课程名称（去除空值与重复）
func lessonCourseNames(lessons []byytapi.LessonSearchItem) []string {
	names := make([]string, 0, len(lessons))
	for _, lesson := range lessons {
		names = append(names, strings.TrimSpace(lesson.Course.NameZh))
	}
	return uniqueNonEmptyStrings(names)
}

// lessonTeacherNames 提取教学班教师姓名集合
func lessonTeacherNames(lesson byytapi.LessonSearchItem) map[string]struct{} {
	set := make(map[string]struct{}, len(lesson.TeacherAssignmentList))
	for _, assignment := range lesson.TeacherAssignmentList {
		if name := strings.TrimSpace(assignment.Person.NameZh); name != "" {
			set[name] = struct{}{}
		}
	}
	return set
}
