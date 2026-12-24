package hostmonitor

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

type Process struct {
	PID        int     `json:"pid"`
	Name       string  `json:"name"`
	Command    string  `json:"command"`
	CPU        float64 `json:"cpu"`
	Memory     uint64  `json:"memory"`
	StartToken string  `json:"startToken"`
}

var processLine = regexp.MustCompile(`^\s*(\d+)\s+(\d+)\s+([\d.]+)\s+(\d+)\s+(.+)$`)

func parseProcesses(data string, identities map[int]string) []Process {
	rows := []Process{}
	for _, line := range strings.Split(data, "\n") {
		fields := processLine.FindStringSubmatch(line)
		if fields == nil {
			continue
		}
		pid, e1 := strconv.Atoi(fields[1])
		uid, e2 := strconv.Atoi(fields[2])
		cpu, e3 := strconv.ParseFloat(fields[3], 64)
		rss, e4 := strconv.ParseUint(fields[4], 10, 54)
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil || pid < 1 {
			continue
		}
		row := Process{PID: pid, Name: fields[5], CPU: cpu, Memory: rss * 1024}
		// Keep the full command line local to the owning user's entries.
		if uid == os.Getuid() {
			row.Command = fields[5]
			row.StartToken = identities[pid]
		}
		rows = append(rows, row)
	}
	return rows
}

func readProcessNames(identities map[int]string) ([]Process, error) {
	data, err := command(5*time.Second, "/bin/ps", "-axww", "-o", "pid=,uid=,%cpu=,rss=,comm=")
	if err != nil {
		return nil, fmt.Errorf("读取进程失败: %w", err)
	}
	return parseProcesses(string(data), identities), nil
}

func ReadProcesses() ([]Process, error) {
	rows, err := readProcessNames(ownedProcessTimes())
	if err != nil {
		return nil, err
	}
	if commands, err := command(5*time.Second, "/bin/ps", "-xww", "-U", strconv.Itoa(os.Getuid()), "-o", "pid=,command="); err == nil {
		lines := make(map[int]string)
		for _, line := range strings.Split(strings.TrimSpace(string(commands)), "\n") {
			pid, text, ok := strings.Cut(strings.TrimLeft(line, " "), " ")
			if id, err := strconv.Atoi(pid); ok && err == nil {
				lines[id] = strings.TrimSpace(text)
			}
		}
		for i := range rows {
			if full := lines[rows[i].PID]; full != "" && rows[i].Command != "" {
				rows[i].Command = full
			}
		}
	}
	return rows, nil
}

func processToken(p *unix.KinfoProc) string {
	uid := os.Getuid()
	if uid == 0 || uid != os.Geteuid() || p.Eproc.Pcred.P_ruid != uint32(uid) ||
		p.Eproc.Ucred.Uid != uint32(uid) || p.Proc.P_pid <= 1 ||
		p.Proc.P_pid == int32(os.Getpid()) || p.Proc.P_starttime.Sec <= 0 {
		return ""
	}
	return fmt.Sprintf("%d.%06d", p.Proc.P_starttime.Sec, p.Proc.P_starttime.Usec)
}

func ownedProcessTimes() map[int]string {
	tokens := make(map[int]string)
	procs, _ := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	for _, p := range procs {
		if token := processToken(&p); token != "" {
			tokens[int(p.Proc.P_pid)] = token
		}
	}
	return tokens
}

func TerminateProcess(pid int, startToken string) error {
	if pid <= 1 || pid > 1<<31-1 || pid == os.Getpid() || startToken == "" {
		return fmt.Errorf("此进程不可由 Hatch 结束")
	}
	current, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || current.Proc.P_pid != int32(pid) || processToken(current) != startToken {
		return fmt.Errorf("进程已退出、已被替换或不属于当前用户")
	}
	if err := unix.Kill(pid, unix.SIGTERM); err != nil {
		return fmt.Errorf("无法向进程发送结束请求: %w", err)
	}
	return nil
}

type ProcessInfo = Process

// TopProcesses takes ownership of rows. Break CPU ties by RSS, then PID.
func TopProcesses(rows []Process, limit int) []ProcessInfo {
	if limit <= 0 {
		limit = 20
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.CPU != b.CPU {
			return a.CPU > b.CPU
		}
		if a.Memory != b.Memory {
			return a.Memory > b.Memory
		}
		return a.PID < b.PID
	})
	return slices.Clone(rows[:min(limit, len(rows))])
}
