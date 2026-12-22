package main

import (
	"fmt"
	"strings"

	"github.com/Hacinsl/Meowpick-AutoReview/log"
	byytapi "github.com/Hacinsl/byytAPI"
)

// autoCorrect 在正常校验未通过时尝试自动修正课程信息。
// lessons 为按课程代码、开课部门搜索到的全部教学班，candidates 为其代码与校区均匹配的子集；
// 修正成功返回 (true, "", nil)；修正失败返回 (false, 具体拒绝原因, nil)。
func (r *Reviewer) autoCorrect(course *ProposalCourse, lessons, candidates []byytapi.LessonSearchItem, campuses []string) (bool, string, error) {
	name := strings.TrimSpace(course.Name)
	code := strings.TrimSpace(course.Code)
	department := strings.TrimSpace(course.Department)

	// 分支 1：代码、开课院系、教师匹配，课程名称相似度大于 80% 时修正名称
	for _, lesson := range candidates {
		sysName := strings.TrimSpace(lesson.Course.NameZh)
		if sysName == "" || sysName == name {
			continue
		}
		if courseNameSimilarity(name, sysName) <= r.opts.NameSimilarityThreshold {
			continue
		}
		if !categoryCorrectable(course.Category, lesson) {
			continue
		}
		matched, err := r.matchTeachers(course.Teachers, lesson)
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
		nameLessons, err := r.lessons.Search(name, department, r.opts.WidenedSemesters)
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
			matched, err := r.matchTeachers(course.Teachers, lesson)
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
		matched, err := r.matchTeachers(course.Teachers, lesson)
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
		allDeptLessons, err := r.lessons.Search(code, "", r.opts.WidenedSemesters)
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
			matched, err := r.matchTeachers(course.Teachers, lesson)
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
	return false, r.diagnoseRejectReason(course, allLessons), nil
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
