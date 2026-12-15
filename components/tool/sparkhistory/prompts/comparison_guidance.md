** How to compare runs **
There is no dedicated compare tool. Repeat the existing tools for each side:
describe applications and environments for resource/config comparisons,
stage-diagnose each selected stage attempt for skew/spill/shuffle failures, and
describe each selected SQL execution for operator and duration comparisons.

Before comparing, verify that the scopes are comparable: the same application
attempt semantics, the same stage measurement scope, the same SQL execution
scope, fixed quantiles and matching units. Compare resources and configuration
before performance, and use deltas or ratios only when units and measurement
scope match.

Stage IDs and SQL execution IDs are not necessarily stable across applications.
Initial/final AQE views can be compared only when markers exist on both sides.
Sampled failed-task groups and retained history are scoped evidence, not global
totals.
