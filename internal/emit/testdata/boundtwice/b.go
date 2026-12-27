package boundtwice

type Logger struct{}

func (l *Logger) Info(msg string) {}

// Two method values of one method: the compiler makes a wrapper for each.
func A(l *Logger) func(string) { return l.Info }

func B(l *Logger) func(string) { return l.Info }
