package task

import "regexp"

var idRe = regexp.MustCompile(`^T-[1-9][0-9]{0,8}$`)

// ValidID 判断字符串是不是一个合法的任务 id（`T-` 加一个不超过 9 位、不带前导零的数）。
// 任务号是简报首行与 lumen mcp 返回文本里对任务的指代。
func ValidID(id string) bool { return idRe.MatchString(id) }
