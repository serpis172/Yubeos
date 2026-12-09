package health

import (
	"os"
	"runtime"
	"strconv"
	"strings"
)

// ObserveSystem turns the host's load average and memory use into one observation (rules system.load and
// system.memory). It reads /proc, so it reports nothing where those files do not exist (a test, a non-Linux host)
// rather than inventing an idle machine.
func ObserveSystem() (Observation, bool) {
	load, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return Observation{}, false
	}
	mem, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return Observation{}, false
	}
	return parseSystem(string(load), string(mem), runtime.NumCPU())
}

// parseSystem reads the first load-average field and MemTotal/MemAvailable. Memory use is total minus available: a
// page cache that the kernel can drop is not pressure, which is why MemAvailable is the number to use.
func parseSystem(loadavg, meminfo string, cores int) (Observation, bool) {
	fields := strings.Fields(loadavg)
	if len(fields) == 0 {
		return Observation{}, false
	}
	load1, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return Observation{}, false
	}
	if cores < 1 {
		cores = 1
	}
	var totalKiB, availKiB float64
	for _, line := range strings.Split(meminfo, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) == 0 {
			continue
		}
		n, err := strconv.ParseFloat(fields[0], 64)
		if err != nil {
			continue
		}
		switch key {
		case "MemTotal":
			totalKiB = n
		case "MemAvailable":
			availKiB = n
		}
	}
	if totalKiB <= 0 {
		return Observation{}, false
	}
	usedPct := int((totalKiB - availKiB) / totalKiB * 100)
	if usedPct < 0 {
		usedPct = 0
	}
	if usedPct > 100 {
		usedPct = 100
	}
	return Observation{
		Kind:        "system",
		Subject:     "system",
		Label:       "this host",
		LoadPerCore: load1 / float64(cores),
		MemoryPct:   usedPct,
	}, true
}
