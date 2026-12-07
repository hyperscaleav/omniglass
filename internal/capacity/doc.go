// Package capacity holds the shared, pure types of the capacity model (epic
// #3281): what a deployment is asked to carry (Volume), what each unit of work
// costs (UnitCost, HostClass), how busy each queue is (QueueReading), and what
// the model answers (Result).
//
// It performs no I/O and imports no storage, bus or api package, so every
// later slice (the generated cost table, live attribution, the queue reporter,
// sizing, the API and the console page) builds against one vocabulary and the
// definitional arithmetic is unit-testable without infrastructure.
//
// Placement words are evaluation key, partition and holder; the model never
// says "owner" for where an evaluation runs.
package capacity
