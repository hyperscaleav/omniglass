package capacity

// QueueUnit names what a queue's arrival counts, so a rate read at the queue
// says what it is a rate of. Empty for a queue not priced by an arrival.
func QueueUnit(q Queue) string {
	switch q {
	case QueueIngest:
		return "samples"
	case QueueEvaluation:
		return "evaluations"
	case QueueCalcTick:
		return "calc evaluations"
	case QueueDatabasePool:
		return "database seconds"
	case QueueSweep:
		return "sweep passes"
	case QueueOutbox:
		return "outbox rows"
	case QueueServerCPU:
		return "CPU seconds"
	}
	return ""
}
