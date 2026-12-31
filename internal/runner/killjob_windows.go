package runner

import (
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	killJob     windows.Handle // never closed: Windows closes it when the process ends, and kills what is still in the job
	killJobOnce sync.Once
	killJobErr  error
)

// killTreeOnExit puts this process in a job object that kills every process still in it when
// the last handle to the job closes, i.e. when this process ends. Its children inherit the job.
func killTreeOnExit() error {
	killJobOnce.Do(func() {
		job, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			killJobErr = err
			return
		}
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
			killJobErr = err
			windows.CloseHandle(job)
			return
		}
		if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
			killJobErr = err
			windows.CloseHandle(job)
			return
		}
		killJob = job
	})
	return killJobErr
}
