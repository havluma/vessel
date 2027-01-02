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

	// childJob is a job of some children only, not of this process: what else it starts lives on.
	childJob = sync.OnceValues(newKillJob)
)

// newKillJob is a job object that kills what is in it when its last handle closes.
func newKillJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

// endWithMe makes the child pid end when this process does, however it ends (Windows ends no
// children by itself, and at an exit a cancelled context may have no time to).
func endWithMe(pid int) error {
	job, err := childJob()
	if err != nil {
		return err
	}
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(p)
	return windows.AssignProcessToJobObject(job, p)
}

// killTreeOnExit puts this process in a job object that kills every process still in it when
// the last handle to the job closes, i.e. when this process ends. Its children inherit the job.
func killTreeOnExit() error {
	killJobOnce.Do(func() {
		job, err := newKillJob()
		if err != nil {
			killJobErr = err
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
