package runtime

import "go.putnami.dev/logger"

// runtimeLog is the logger the runtime writes its own records to: the default
// framework logger, so they follow the workload's other records. Before the
// application exports its logs they reach stdout; while the telemetry the
// environment turns on exports them, they reach the collector. Tests replace
// it to read what the runtime logs.
var runtimeLog = func() *logger.Logger {
	return logger.Default().Named("cloud.runtime")
}
