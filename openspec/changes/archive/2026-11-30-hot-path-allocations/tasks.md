# Tasks

## 1. Remove admission churn

- [x] 1.1 Reuse the budget waiter and reset its `Once` per grant; verify the permit allocation test stays within budget.

## 2. Remove command-path churn

- [x] 2.1 Wrap each connection once and match the command with `bytes.EqualFold`; verify the server suite and an allocation benchmark for a cache-hit command.
- [x] 2.2 Remove the duplicate lowercasing in the fork's dispatch path, and verify command routing tests still pass.

## 3. Unblock the cache

- [x] 3.1 Make snapshot capture avoid holding the mutation lock across the traversal, and verify a test where hits succeed while a snapshot runs.
- [x] 3.2 Verify snapshot consistency at the maximum entry count.

## 4. Reduce batch and tensor churn

- [x] 4.1 Skip the pooling fan-out below a threshold and verify the pooling benchmark does not regress.
- [x] 4.2 Reuse input buffers where the ORT lifetime permits, and verify the zero-copy and parity tests pass.
- [x] 4.3 Reuse batch scratch slices, and verify the batcher allocation benchmark.

## 5. Gate the result

- [x] 5.1 Add allocation budgets to the existing benchmarks, and verify a deliberately regressed allocation count fails the budget check.

## Workflow follow-up

- Archive the change after the allocation budgets run in the required CI job.
