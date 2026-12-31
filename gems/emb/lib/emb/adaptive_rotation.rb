# frozen_string_literal: true

module Emb
  # Each slot is exclusively checked out. Only the per-model baseline is shared;
  # never hold its lock across network I/O or count time spent waiting for a slot.
  class AdaptiveRotation
    class Baseline
      def initialize
        @samples = 0
        @mean = 0.0
      end

      def slow?(elapsed)
        slow = @samples >= 4 && elapsed > @mean * 1.35 && elapsed > @mean + 0.015
        @samples += 1 if @samples < 16
        @mean += (elapsed - @mean) / @samples
        slow
      end
    end

    def initialize(size)
      @models = {}
      @lock = Mutex.new
      @remaining = Array.new(size, 0)
      @retire = Array.new(size, false)
    end

    def with(idx, connection, command)
      if @retire[idx]
        connection.close
        @retire[idx] = false
      end
      return yield connection unless command&.size == 3 && command.first == 'EMB'

      started = Process.clock_gettime(Process::CLOCK_MONOTONIC)
      result = yield connection
      elapsed = Process.clock_gettime(Process::CLOCK_MONOTONIC) - started
      # Very fast replies (usually cache hits) aren't an inference baseline.
      record(idx, command[1], elapsed) if elapsed >= 0.005
      result
    end

    private

    def record(idx, model, elapsed)
      slow = @lock.synchronize { (@models[model] ||= Baseline.new).slow?(elapsed) }
      # Two outliers in four measured calls, not a single slow query.
      if slow && @remaining[idx].positive?
        @retire[idx] = true
        @remaining[idx] = 0
      elsif slow
        @remaining[idx] = 3
      elsif @remaining[idx].positive?
        @remaining[idx] -= 1
      end
    end
  end
  private_constant :AdaptiveRotation
end
