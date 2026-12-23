# frozen_string_literal: true

require_relative 'values_reply'

module Emb
  # An explicit per-model contract: results are invariant to batch membership,
  # and every replica accepts at least these request sizes. Never shrink a
  # command the server might truncate or reject, or grow one past those bounds.
  class TextPacking
    def initialize(max_texts:, max_command_bytes:, by_length: [], deduplicate: [])
      @max_texts = positive_limit(:max_texts, max_texts)
      @max_bytes = positive_limit(:max_command_bytes, max_command_bytes)
      @by_length = models(by_length)
      @deduplicate = models(deduplicate)
    end

    # Preserve each loader key (including all texts of a multi-text item).
    # Existing share dispatch, error isolation and result mapping then apply
    # without a second loader or cross-command dependencies.
    def repack(items, slices, chunk)
      return slices unless sortable?(items, chunk)

      cost = padding_cost(slices, chunk)
      return slices unless cost

      ordered = items.sort_by.with_index { |item, index| [width(item[2]), index] }
      candidate = yield ordered
      return slices unless candidate.size == slices.size

      (padding_cost(candidate, chunk) || cost) < cost ? candidate : slices
    end

    # Only eliminate repeats *within* an existing command. The original text
    # count, not the unique count, determines eligibility and share boundaries.
    def positions(model, texts, chunk)
      return unless @deduplicate.include?(model) && texts.size.between?(2, chunk)
      return unless fits?(model, texts)

      index = {}
      texts.each { |text| index[text] ||= index.size }
      index if index.size < texts.size
    end

    # Shared by eager and deferred plain EMB calls. Expand before decoding so
    # repeated rows produce independent mutable vectors, not aliased Arrays.
    def self.embed(client, model, texts, format)
      packing = client.text_packing if client.respond_to?(:text_packing)
      index = packing.positions(model, texts, client.batch_size) if packing
      return query(client, model, texts, format) unless index

      # Snapshot positions before I/O: another thread can mutate eager inputs
      # while redis-client waits for a reply.
      positions = texts.map { |text| index.fetch(text) }
      reply = query(client, model, index.keys, format)
      return expand_values(reply, positions, index.size) if format == :values

      expand(reply.is_a?(Array) ? reply : [reply], positions, index.size)
    end

    def self.query(client, model, wire, format)
      return client.send_command('EMB', model.to_s, 'VALUES', *wire) if format == :values

      client.send_command('EMB', model.to_s, *wire)
    end

    def self.expand(rows, positions, count)
      raise ShortReplyError, "expected #{count} reply entries, got #{rows.size}" if rows.size < count

      positions.map! { |position| rows[position] }
    end

    def self.expand_values(reply, positions, count)
      pairs = reply.is_a?(Hash) ? reply : reply.each_slice(2).to_h
      shape = pairs.fetch('shape')
      rows = ValuesReply.rows(shape, pairs.fetch('values'))
      pairs.merge('shape' => [positions.size, shape[1]], 'values' => expand(rows, positions, count).flatten(1))
    end

    private_class_method :query, :expand, :expand_values

    private

    def positive_limit(name, value)
      return value if value.is_a?(Integer) && value.positive?

      raise ArgumentError, "#{name} must be a positive Integer"
    end

    def models(names)
      unless names.is_a?(Array) && names.all? { |name| name.is_a?(String) || name.is_a?(Symbol) }
        raise ArgumentError, 'text packing requires an array of batch-invariant model names'
      end

      names.map(&:to_sym)
    end

    def sortable?(items, chunk)
      _, model, _, format = items.first
      return false unless chunk > 1 && @by_length.include?(model)

      items.all? { |item| item[1] == model && item[3] == format }
    end

    def width(text)
      text.is_a?(Array) ? text.max_by(&:bytesize)&.bytesize.to_i : text.bytesize
    end

    # Summed padded bytes approximate token work. A byte sort is deliberately
    # conservative: reject ties, fragmentation and either over-limit layout.
    def padding_cost(slices, chunk)
      slices.sum do |slice|
        texts = slice.flat_map { |item| item[2] }
        return nil if texts.size > chunk || !fits?(slice.first[1], texts)

        texts.size * width(texts)
      end
    end

    # Each RESP array/bulk header (and trailing CRLF) fits in 25 bytes for a
    # 64-bit length. Allow for EMB, model and VALUES. Do not move a literal
    # format keyword into or out of the first text position.
    def fits?(model, texts)
      return false if texts.size > @max_texts

      bytes = (4 * 25) + 9 + model.to_s.bytesize
      texts.all? do |text|
        next false unless text.is_a?(String) && !keyword?(text)

        bytes += 25 + text.bytesize
        bytes <= @max_bytes
      end
    end

    def keyword?(text)
      keyword = case text.bytesize
                when 4 then 'BLOB'
                when 6 then 'VALUES'
                else return false
                end
      bytes = text.encoding.ascii_compatible? ? text : text.b
      bytes.casecmp(keyword).zero?
    end
  end
end
