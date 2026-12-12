package main

import (
	"log"
	"os/exec"
	"unsafe"

	"golang.org/x/sys/windows"
)

// killJob holds every croc child. Windows closes it when multi-ui exits in any
// way (even when killed), and KILL_ON_JOB_CLOSE then ends the children and
// their own croc 1-1 children, so no sender keeps its room open.
var killJob windows.Handle

func init() {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		log.Printf("job object: %v", err)
		return
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		log.Printf("job object: %v", err)
		windows.CloseHandle(h)
		return
	}
	killJob = h
}

func prepareChild(cmd *exec.Cmd) {}

// adoptChild puts a started child into the job.
func adoptChild(cmd *exec.Cmd) {
	if killJob == 0 || cmd.Process == nil {
		return
	}
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(p)
	_ = windows.AssignProcessToJobObject(killJob, p)
}
