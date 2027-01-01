package process

import (
	"path/filepath"
	"strconv"
	"strings"
)

// Expand returns one spec for each instance. It is the only place that decides
// what the instances of a process are called and which files belong to them:
// web with web.pid becomes web-1 with web-1.pid, web-2 with web-2.pid, and so
// on. A single instance keeps its name and files.
func (s *Spec) Expand() []Spec {
	if s.Instances <= 1 {
		return []Spec{*s.DeepCopy()}
	}
	specs := make([]Spec, s.Instances)
	for i := range specs {
		suffix := "-" + strconv.Itoa(i+1)
		one := s.DeepCopy()
		one.Name += suffix
		one.Instances = 1
		one.PIDFile = suffixFile(one.PIDFile, suffix)
		one.Log.File.StdoutPath = suffixFile(one.Log.File.StdoutPath, suffix)
		one.Log.File.StderrPath = suffixFile(one.Log.File.StderrPath, suffix)
		specs[i] = *one
	}
	return specs
}

// suffixFile puts suffix in front of the extension.
func suffixFile(path, suffix string) string {
	if path == "" {
		return ""
	}
	ext := filepath.Ext(path)
	if ext == filepath.Base(path) {
		ext = "" // a name like .pid is not an extension
	}
	return strings.TrimSuffix(path, ext) + suffix + ext
}
