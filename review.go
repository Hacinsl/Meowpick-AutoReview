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

const (
	// strictSearchSemesterCount 严格匹配阶段优先搜索的最近学期数
	strictSearchSemesterCount = 2
	// widenedSearchSemesterCount 最近 strictSearchSemesterCount 个学期内没有严格匹配时，扩大到搜索的学期数
	widenedSearchSemesterCount = 4
)

var (
	byytClientMu sync.Mutex
	byytClient   *byytapi.Client
)

// getByytClient 懒加载 byyt 客户端，凭据直接从全局配置 c 读取
func getByytClient() (*byytapi.Client, error) {
	byytClientMu.Lock()
	defer byytClientMu.Unlock()

	if byytClient != nil {
		return byytClient, nil
	}
	if c == nil {
		return nil, fmt.Errorf("byyt client is not configured: config is nil")
	}

	rawUUID := strings.TrimSpace(c.Uuid)
	base := strings.TrimSpace(c.SsoServerAPIBase)
	if rawUUID == "" || base == "" {
		return nil, fmt.Errorf("byyt client is not configured: uuid and ssoServerAPIBase are required")
	}
	u, err := uuid.Parse(rawUUID)
	if err != nil {
		return nil, fmt.Errorf("parse uuid: %w", err)
	}
	c, err := byytapi.NewFromURL(u, base)
	if err != nil {
		return nil, fmt.Errorf("create byyt client: %w", err)
	}
	byytClient = c
	log.Info("Initialized byyt client")
	return byytClient, nil
}

// reviewProposal 调用 byyt 查课接口验证提案中的课程信息。
// 按课程代码 + 开课部门在最近两个学期的教学班里搜索并做严格匹配，没有严格匹配时扩大到最近四个学期，
// 再按上课校区筛选；搜不到视为拒绝。
// 找到后比对课程名称、课程类型与教师姓名，全部一致才返回 true；
// 教师姓名一致时，若提案中的教师缺少教师 ID（新增教师），会查询其职称并回填到提案。
// 若未直接通过，会尝试自动修正提案中的课程信息（就地修改 p.Course）：
//  1. 课程代码、开课院系、教师匹配且课程名称相似度大于 80% 时，修正课程名称；
//  2. 课程名称、开课院系、教师匹配但课程代码错误时，修正课程代码；
//  3. 上述信息正确或被修正正确后，课程类型不匹配时直接修正课程类型；
//  4. 课程代码、课程名称、教师匹配但开课院系错误时，忽略开课院系重新搜索并修正开课院系。
//
// 返回值：
//   - passed 为 true 表示审核通过；
//   - passed 为 false 且 err 为 nil 时，rejectReason 为对应拒绝分支的具体原因；
//   - error 仅表示初始化或调用过程中的错误，程序自身调用失败不会被视为提案不通过。
func reviewProposal(p *Proposal) (passed bool, rejectReason string, err error) {
	if p == nil || p.Course == nil {
		return false, "", fmt.Errorf("proposal or proposal course is nil")
	}

	course := p.Course
	// 部分提案会把职称写进教师姓名（如「袁龙图讲师」），先接入大模型单轮对话清洗职称后缀再参与匹配
	for _, t := range course.Teachers {
		if t == nil {
			continue
		}
		rawName := strings.TrimSpace(t.Name)
		clean, title, err := cleanTeacherName(rawName)
		if err != nil {
			return false, "", fmt.Errorf("clean teacher name %q: %w", rawName, err)
		}
		if clean != rawName {
			log.Warn("Cleaned teacher name with title suffix: %q -> %q (title %q)", rawName, clean, title)
			t.Name = clean
		}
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

	client, err := getByytClient()
	if err != nil {
		return false, "", err
	}

	// 部分提案会把班级编号写进课程代码（如 STAT2503.03），先机械去掉末尾的班级编号
	if normalized := normalizeCourseCode(code); normalized != code {
		log.Warn("Auto-corrected course code: %q -> %q", code, normalized)
		code = normalized
		course.Code = normalized
	}

	// 先在最近 strictSearchSemesterCount 个学期内搜索教学班并严格匹配；
	// 提案中的开课院系可能填错（接口遇到未知院系名会直接报错），此时退化为不限开课院系搜索，
	// 交给后续自动修正分支处理
	lessons, err := searchLessonsWithDepartmentFallback(client, code, department, strictSearchSemesterCount)
	if err != nil {
		return false, "", err
	}

	// 优先匹配课程代码、开课部门、上课校区都一致的教学班
	candidates := filterLessonsByCourse(lessons, code, department, wantedCampuses)
	log.Debug("Proposal %s filtered %d candidate lesson(s) by code %q, department %q, campuses %v: %s",
		p.ID, len(candidates), code, department, wantedCampuses, describeLessons(candidates, 10))

	matchedLesson, err := strictMatchLesson(p.ID, course, candidates)
	if err != nil {
		return false, "", err
	}
	if matchedLesson != nil {
		log.Info("Proposal %s passed review: matched lesson %q (category %s)",
			p.ID, strings.TrimSpace(matchedLesson.Course.NameZh), strings.TrimSpace(matchedLesson.CourseType.NameZh))
		return true, "", nil
	}

	// 最近 strictSearchSemesterCount 个学期内没有严格匹配的教学班，扩大到
	// widenedSearchSemesterCount 个学期重新搜索，再尝试严格匹配
	log.Info("Proposal %s has no strict match in latest %d semester(s), widening search to %d semester(s)",
		p.ID, strictSearchSemesterCount, widenedSearchSemesterCount)
	lessons, err = searchLessonsWithDepartmentFallback(client, code, department, widenedSearchSemesterCount)
	if err != nil {
		return false, "", err
	}
	candidates = filterLessonsByCourse(lessons, code, department, wantedCampuses)
	log.Debug("Proposal %s filtered %d candidate lesson(s) in latest %d semester(s) by code %q, department %q, campuses %v: %s",
		p.ID, len(candidates), widenedSearchSemesterCount, code, department, wantedCampuses, describeLessons(candidates, 10))

	matchedLesson, err = strictMatchLesson(p.ID, course, candidates)
	if err != nil {
		return false, "", err
	}
	if matchedLesson != nil {
		log.Info("Proposal %s passed review: matched lesson %q (category %s) in latest %d semester(s)",
			p.ID, strings.TrimSpace(matchedLesson.Course.NameZh), strings.TrimSpace(matchedLesson.CourseType.NameZh), widenedSearchSemesterCount)
		return true, "", nil
	}

	// 严格匹配未通过（包括候选教学班为空的情况），仍尝试自动修正
	// 课程名称、课程代码或课程类型，避免过早拒绝可修正的提案
	log.Info("Proposal %s did not strictly match any lesson, trying auto-correction", p.ID)
	ok, reason, err := autoCorrectProposal(course, client, lessons, candidates, wantedCampuses)
	if err != nil {
		return false, "", err
	}
	if ok {
		log.Info("Proposal %s passed review after auto-correction: course %q, code %s, category %s",
			p.ID, strings.TrimSpace(course.Name), strings.TrimSpace(course.Code), strings.TrimSpace(course.Category))
		return true, "", nil
	}
	log.Info("Proposal %s rejected: %s", p.ID, reason)
	return false, reason, nil
}

// strictMatchLesson 在候选教学班中查找课程名称、课程类型与任课教师姓名集合均与提案完全一致的教学班。
// 未找到时返回 (nil, nil)；error 仅表示教师职称查询等调用过程中的错误。
func strictMatchLesson(proposalID string, course *ProposalCourse, candidates []byytapi.LessonSearchItem) (*byytapi.LessonSearchItem, error) {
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
		matched, err := matchTeachers(course.Teachers, lesson)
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

// searchLessons 在最近 semesterCount 个学期内按课程代码或名称关键词 + 开课部门分页搜索教学班；
// department 为空字符串时不限制开课部门
func searchLessons(client *byytapi.Client, keyword, department string, semesterCount int) ([]byytapi.LessonSearchItem, error) {
	semesters, err := latestSemesters(client, semesterCount)
	if err != nil {
		return nil, err
	}
	return searchLessonsInSemesters(client, keyword, department, semesters)
}

// searchLessonsWithDepartmentFallback 在最近 semesterCount 个学期内按课程代码或名称关键词搜索教学班；
// 提案中的开课院系可能填错（接口遇到未知院系名会直接报错），带院系搜索失败时退化为不限开课院系搜索，
// 交给后续自动修正分支处理
func searchLessonsWithDepartmentFallback(client *byytapi.Client, keyword, department string, semesterCount int) ([]byytapi.LessonSearchItem, error) {
	lessons, err := searchLessons(client, keyword, department, semesterCount)
	if err == nil {
		return lessons, nil
	}
	if strings.TrimSpace(department) == "" {
		return nil, err
	}
	log.Warn("Lesson search with department %q failed: %v, retrying without department filter", department, err)
	return searchLessons(client, keyword, "", semesterCount)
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

// autoCorrectProposal 在正常校验未通过时尝试自动修正课程信息。
// lessons 为按课程代码、开课部门搜索到的全部教学班，candidates 为其代码与校区均匹配的子集；
// 修正成功返回 (true, "", nil)；修正失败返回 (false, 具体拒绝原因, nil)。
func autoCorrectProposal(course *ProposalCourse, client *byytapi.Client, lessons, candidates []byytapi.LessonSearchItem, campuses []string) (bool, string, error) {
	name := strings.TrimSpace(course.Name)
	code := strings.TrimSpace(course.Code)
	department := strings.TrimSpace(course.Department)

	// 分支 1：代码、开课院系、教师匹配，课程名称相似度大于 80% 时修正名称
	for _, lesson := range candidates {
		sysName := strings.TrimSpace(lesson.Course.NameZh)
		if sysName == "" || sysName == name {
			continue
		}
		if courseNameSimilarity(name, sysName) <= 0.8 {
			continue
		}
		if !categoryCorrectable(course.Category, lesson) {
			continue
		}
		matched, err := matchTeachers(course.Teachers, lesson)
		if err != nil {
			return false, "", err
		}
		if !matched {
			continue
		}
		course.Name = sysName
		applyCategoryCorrection(course, lesson)
		log.Warn("Auto-corrected course name: %q -> %q (similarity > 80%%)", name, sysName)
		return true, "", nil
	}

	// 分支 2：名称、开课院系、教师匹配但课程代码错误时，按名称重新搜索并修正代码
	var nameCandidates []byytapi.LessonSearchItem
	if name != "" {
		nameLessons, err := searchLessons(client, name, department, widenedSearchSemesterCount)
		if err != nil {
			// 开课院系填错时接口会直接报错，跳过该分支交给后续分支处理
			log.Warn("Lesson search for name %q with department %q failed: %v", name, department, err)
			nameLessons = nil
		}
		for _, lesson := range nameLessons {
			if strings.TrimSpace(lesson.OpenDepartment.NameZh) != department {
				continue
			}
			if !lessonHasCampus(lesson, campuses) {
				continue
			}
			nameCandidates = append(nameCandidates, lesson)
			if strings.TrimSpace(lesson.Course.NameZh) != name {
				continue
			}
			sysCode := strings.TrimSpace(lesson.Course.Code)
			if sysCode == "" || strings.EqualFold(sysCode, code) {
				continue
			}
			if !categoryCorrectable(course.Category, lesson) {
				continue
			}
			matched, err := matchTeachers(course.Teachers, lesson)
			if err != nil {
				return false, "", err
			}
			if !matched {
				continue
			}
			course.Code = sysCode
			applyCategoryCorrection(course, lesson)
			log.Warn("Auto-corrected course code: %q -> %q", code, sysCode)
			return true, "", nil
		}
	}

	// 分支 3：代码、名称、开课院系、教师均匹配，课程类型不匹配时直接修正类型
	for _, lesson := range candidates {
		if strings.TrimSpace(lesson.Course.NameZh) != name {
			continue
		}
		sysCategory := strings.TrimSpace(lesson.CourseType.NameZh)
		if sysCategory == "" || sysCategory == strings.TrimSpace(course.Category) {
			continue
		}
		matched, err := matchTeachers(course.Teachers, lesson)
		if err != nil {
			return false, "", err
		}
		if !matched {
			continue
		}
		log.Warn("Auto-corrected course category: %q -> %q", strings.TrimSpace(course.Category), sysCategory)
		course.Category = sysCategory
		return true, "", nil
	}

	// 分支 4：代码、名称、教师匹配，但开课院系不匹配时，忽略开课院系重新搜索并修正开课院系
	if code != "" && name != "" {
		allDeptLessons, err := searchLessons(client, code, "", widenedSearchSemesterCount)
		if err != nil {
			return false, "", err
		}
		for _, lesson := range allDeptLessons {
			if !strings.EqualFold(strings.TrimSpace(lesson.Course.Code), code) {
				continue
			}
			if strings.TrimSpace(lesson.Course.NameZh) != name {
				continue
			}
			sysDepartment := strings.TrimSpace(lesson.OpenDepartment.NameZh)
			if sysDepartment == "" || sysDepartment == department {
				continue
			}
			if !lessonHasCampus(lesson, campuses) {
				continue
			}
			if !categoryCorrectable(course.Category, lesson) {
				continue
			}
			matched, err := matchTeachers(course.Teachers, lesson)
			if err != nil {
				return false, "", err
			}
			if !matched {
				continue
			}
			course.Department = sysDepartment
			applyCategoryCorrection(course, lesson)
			log.Warn("Auto-corrected open department: %q -> %q", department, sysDepartment)
			return true, "", nil
		}
	}

	// 所有修正分支均未命中，根据候选教学班诊断具体的拒绝原因
	allLessons := make([]byytapi.LessonSearchItem, 0, len(candidates)+len(nameCandidates))
	allLessons = append(allLessons, candidates...)
	allLessons = append(allLessons, nameCandidates...)
	if len(allLessons) == 0 {
		if len(filterLessonsByCodeAndDepartment(lessons, code, department)) == 0 {
			return false, fmt.Sprintf("教务系统中未找到课程代码「%s」、开课院系「%s」匹配的教学班", code, department), nil
		}
		return false, fmt.Sprintf("教务系统中课程代码「%s」、开课院系「%s」的教学班均不包含校区「%s」", code, department, strings.Join(campuses, "、")), nil
	}
	return false, diagnoseRejectReason(course, allLessons), nil
}

// diagnoseRejectReason 在自动修正失败后，根据候选教学班给出包含具体字段值的拒绝原因
func diagnoseRejectReason(course *ProposalCourse, lessons []byytapi.LessonSearchItem) string {
	name := strings.TrimSpace(course.Name)
	category := strings.TrimSpace(course.Category)
	code := strings.TrimSpace(course.Code)
	department := strings.TrimSpace(course.Department)

	var nameMatchedLessons []byytapi.LessonSearchItem
	for _, lesson := range lessons {
		sysName := strings.TrimSpace(lesson.Course.NameZh)
		if sysName != name && courseNameSimilarity(name, sysName) <= 0.8 {
			continue
		}
		nameMatchedLessons = append(nameMatchedLessons, lesson)
	}
	if len(nameMatchedLessons) == 0 {
		sysNames := lessonCourseNames(lessons)
		return fmt.Sprintf("课程名称与教务系统不一致：提案「%s」，教务系统对应教学班为「%s」（课程代码「%s」、开课院系「%s」）",
			name, joinNames(sysNames), code, department)
	}

	var teacherMatchedLessons []byytapi.LessonSearchItem
	for _, lesson := range nameMatchedLessons {
		if teacherNameSetsMatch(course.Teachers, lesson) {
			teacherMatchedLessons = append(teacherMatchedLessons, lesson)
		}
	}
	if len(teacherMatchedLessons) == 0 {
		// 同一门课可能有多个教学班且教师各不相同，无法确定对应哪个教学班时
		// 只说明未匹配，不把无关教学班的教师姓名拼进拒绝原因。
		proposalTeachers := proposalTeacherNames(course.Teachers)
		return fmt.Sprintf("任课教师与教务系统不一致：提案「%s」，教务系统中课程名称「%s」的教学班未找到教师组合完全匹配的记录",
			joinNames(proposalTeachers), name)
	}

	// 教师匹配后，剩余的差异最可能是课程类型：
	//   - 所有教师匹配的教学班都没有课程类型时，说明教务系统未提供课程类型；
	//   - 存在课程类型非空且与提案不同的教学班时，指出具体的课程类型差异；
	//   - 其余情况（存在课程类型与提案一致的教学班，说明差异在课程代码等其他字段）走兜底提示。
	var sysCategories []string
	categoryMatched := false
	for _, lesson := range teacherMatchedLessons {
		sysCategory := strings.TrimSpace(lesson.CourseType.NameZh)
		if sysCategory == "" {
			continue
		}
		sysCategories = append(sysCategories, sysCategory)
		if sysCategory == category {
			categoryMatched = true
		}
	}
	if len(sysCategories) == 0 {
		return fmt.Sprintf("课程类型与教务系统不一致：提案「%s」，教务系统中课程名称「%s」的教学班未提供课程类型", category, name)
	}
	if !categoryMatched {
		return fmt.Sprintf("课程类型与教务系统不一致：提案「%s」，教务系统为「%s」（课程名称「%s」、课程代码「%s」、开课院系「%s」）",
			category, joinNames(uniqueNonEmptyStrings(sysCategories)), name, code, department)
	}

	return fmt.Sprintf("课程信息与教务系统不一致：提案 名称「%s」、代码「%s」、开课院系「%s」、课程类型「%s」、教师「%s」无法与教务系统对应",
		name, code, department, category, joinNames(proposalTeacherNames(course.Teachers)))
}

// proposalTeacherNames 提取提案教师姓名（去除空值与重复）
func proposalTeacherNames(teachers []*Teacher) []string {
	names := make([]string, 0, len(teachers))
	for _, t := range teachers {
		if t == nil {
			continue
		}
		names = append(names, strings.TrimSpace(t.Name))
	}
	return uniqueNonEmptyStrings(names)
}

// lessonCourseNames 提取教学班课程名称（去除空值与重复）
func lessonCourseNames(lessons []byytapi.LessonSearchItem) []string {
	names := make([]string, 0, len(lessons))
	for _, lesson := range lessons {
		names = append(names, strings.TrimSpace(lesson.Course.NameZh))
	}
	return uniqueNonEmptyStrings(names)
}

// uniqueNonEmptyStrings 去除空白项与重复项，保留原有顺序
func uniqueNonEmptyStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

// joinNames 将名称列表拼接为可读文本，空列表显示为“无”
func joinNames(names []string) string {
	if len(names) == 0 {
		return "无"
	}
	return strings.Join(names, "、")
}

// categoryCorrectable 判断课程类型是否一致或可被修正为教务系统结果
func categoryCorrectable(current string, lesson byytapi.LessonSearchItem) bool {
	sysCategory := strings.TrimSpace(lesson.CourseType.NameZh)
	if sysCategory == strings.TrimSpace(current) {
		return true
	}
	return sysCategory != ""
}

// applyCategoryCorrection 在课程类型不匹配时将课程类型修正为教务系统结果
func applyCategoryCorrection(course *ProposalCourse, lesson byytapi.LessonSearchItem) {
	sysCategory := strings.TrimSpace(lesson.CourseType.NameZh)
	if sysCategory != "" && sysCategory != strings.TrimSpace(course.Category) {
		course.Category = sysCategory
	}
}

// courseNameSimilarity 基于编辑距离计算两个课程名称的相似度（0~1）
func courseNameSimilarity(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	maxLen := len(ra)
	if len(rb) > maxLen {
		maxLen = len(rb)
	}
	if maxLen == 0 {
		return 1
	}

	prev := make([]int, len(rb)+1)
	curr := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		curr[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			curr[j] = min(prev[j]+1, curr[j-1]+1, prev[j-1]+cost)
		}
		prev, curr = curr, prev
	}
	return 1 - float64(prev[len(rb)])/float64(maxLen)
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

// matchTeachers 校验提案教师与教务系统教学班教师是否匹配。
// 教师姓名集合必须完全相同；提案中带有教师 ID 的已有教师直接通过，
// 缺少教师 ID 的新增教师会联网查询职称并回填到提案。
// error 仅表示查询职称过程中的调用错误，调用方需向上传递。
func matchTeachers(teachers []*Teacher, lesson byytapi.LessonSearchItem) (bool, error) {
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
		title, err := getTeacherTitle(name)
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

func lessonTeacherNames(lesson byytapi.LessonSearchItem) map[string]struct{} {
	set := make(map[string]struct{}, len(lesson.TeacherAssignmentList))
	for _, assignment := range lesson.TeacherAssignmentList {
		if name := strings.TrimSpace(assignment.Person.NameZh); name != "" {
			set[name] = struct{}{}
		}
	}
	return set
}
