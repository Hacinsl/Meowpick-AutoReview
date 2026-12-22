package main

import (
	"fmt"
	"strings"

	byytapi "github.com/Hacinsl/byytAPI"
)

// diagnoseRejectReason 在自动修正失败后，根据候选教学班给出包含具体字段值的拒绝原因
func (r *Reviewer) diagnoseRejectReason(course *ProposalCourse, lessons []byytapi.LessonSearchItem) string {
	name := strings.TrimSpace(course.Name)
	category := strings.TrimSpace(course.Category)
	code := strings.TrimSpace(course.Code)
	department := strings.TrimSpace(course.Department)

	var nameMatchedLessons []byytapi.LessonSearchItem
	for _, lesson := range lessons {
		sysName := strings.TrimSpace(lesson.Course.NameZh)
		if sysName != name && courseNameSimilarity(name, sysName) <= r.opts.NameSimilarityThreshold {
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
