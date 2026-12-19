package log

import (
	"fmt"
	"log"
	"os"
)

var logger *log.Logger
var fileLogger *log.Logger
var file *os.File

// EnableDebug 控制是否输出 DEBUG 日志，默认关闭，可在初始化阶段改成指向 true 的指针
var EnableDebug = new(bool)

const logpath = "log.log"

func InitFileLogger() error {
	if logpath != "" {
		var err error
		file, err = os.OpenFile(logpath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			return err
		}
		fileLogger = log.New(file, "", log.LstdFlags|log.Lshortfile|log.LUTC)
		return nil
	}
	return nil
}

func CloseFileLogger() error {
	if file != nil {
		return file.Close()
	}
	return nil
}

func Info(format string, args ...any) {
	logger.Output(2, "[INFO] "+fmt.Sprintf(format, args...))
	if fileLogger != nil {
		fileLogger.Output(2, "[INFO] "+fmt.Sprintf(format, args...))
	}
}
func Warn(format string, args ...any) {
	logger.Output(2, "[WARN] "+fmt.Sprintf(format, args...))
	if fileLogger != nil {
		fileLogger.Output(2, "[WARN] "+fmt.Sprintf(format, args...))
	}
}
func Error(format string, args ...any) {
	logger.Output(2, "[ERROR] "+fmt.Sprintf(format, args...))
	if fileLogger != nil {
		fileLogger.Output(2, "[ERROR] "+fmt.Sprintf(format, args...))
	}
}

func Debug(format string, args ...any) {
	if EnableDebug != nil && *EnableDebug {
		logger.Output(2, "[DEBUG] "+fmt.Sprintf(format, args...))
		if fileLogger != nil {
			fileLogger.Output(2, "[DEBUG] "+fmt.Sprintf(format, args...))
		}
	}
}

func init() {
	logger = log.New(os.Stdout, "", log.LstdFlags|log.LUTC)
}
