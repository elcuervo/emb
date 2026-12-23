# frozen_string_literal: true

require 'spec_helper'

RSpec.describe Emb::TextPacking do
  let(:limits) { { max_texts: 8, max_command_bytes: 4096 } }
  let(:length) { limits.merge(by_length: [:minilm]) }
  let(:dedupe) { limits.merge(deduplicate: ['minilm']) }
  let(:both) { length.merge(dedupe) }
  let(:commands) { [] }

  around { |example| Emb::BatchScope.wrap { example.run } }

  def connect(options, mode: :multi, chunk: 4, &reply)
    client = Emb.new(lazy: mode, batch_size: chunk, text_packing: options)
    allow(client).to receive(:send_command) do |*argv|
      commands << argv
      reply ? reply.call(*argv) : binary_reply(argv.drop(2))
    end
    client
  end

  def binary_reply(texts)
    rows = texts.map { |text| [text.to_i].pack('e') }
    rows.size == 1 ? rows.first : rows
  end

  def envelope(*texts)
    ['dtype', 'FLOAT', 'shape', [texts.size, 1], 'values', texts]
  end

  def force(proxy, texts)
    texts.map { |text| proxy[text] }.map(&:to_a)
  end

  it 'keeps both optimizations off by default and lets a client disable global packing' do
    original = Emb.configuration.text_packing
    baseline = Emb.new(lazy: :multi, batch_size: 4)
    Emb.configure { |config| config.text_packing = both }
    enabled = Emb.new(lazy: :multi, batch_size: 4)
    disabled = Emb.new(lazy: :multi, batch_size: 4, text_packing: nil)
    [baseline, enabled, disabled].each do |client|
      allow(client).to receive(:send_command) do |_, _, *texts|
        commands << texts
        binary_reply(texts)
      end
      %w[1111 2 3333 4].map { |text| client[:minilm][text, text] }.first.to_a
    end
    baseline_groups = [%w[1111 1111 2 2], %w[3333 3333 4 4]]
    expect(commands).to eq(baseline_groups + [%w[2 4], %w[1111 3333]] + baseline_groups)
  ensure
    Emb.configuration.text_packing = original
  end

  it 'changes only the wire grouping, preserving tied lengths, call order and individual text positions' do
    proxy = connect(length)[:minilm]
    pending = [%w[11111 2], %w[3 4], %w[55555 6], %w[7 8]].map { |texts| proxy[*texts] }
    expect(pending.map(&:to_a)).to eq([[[11_111.0], [2.0]], [[3.0], [4.0]], [[55_555.0], [6.0]], [[7.0], [8.0]]])
    expect(commands).to eq([%w[EMB minilm 3 4 7 8], %w[EMB minilm 11111 2 55555 6]])
  end

  it 'does not regroup unlisted models, mixed-model commands, or scopes where sorting adds a share' do
    client = connect(both, chunk: 3)
    force(client[:other], %w[11111 2 33333 4])
    first = client[:minilm]['11111', '11111']
    client[:other]['5']
    first.to_a
    proxy = client[:minilm]
    calls = [proxy['1', '2'], proxy['8888'], proxy['3', '4'], proxy['9999']]
    calls.first.to_a
    expect(commands).to eq([%w[EMB other 11111 2 33333], %w[EMB other 4],
                            %w[EMB.MULTI minilm 11111 minilm 11111 other 5],
                            %w[EMB minilm 1 2 8888], %w[EMB minilm 3 4 9999]])
  end

  it 'preserves the original mixed-format error instead of separating calls by length' do
    proxy = connect(both, chunk: 2)[:minilm]
    a = proxy['1111']
    proxy['2', format: :values]
    proxy['3333']
    proxy['4', format: :values]
    expect { a.to_a }.to raise_error(ArgumentError, /cannot mix/)
    expect(commands).to be_empty
  end

  it 'does not promote literal format keywords to first position in a binary command' do
    proxy = connect(both, chunk: 2)[:minilm]
    force(proxy, %w[11111111 vALUes 22222222 BlOb])
    expect(commands).to eq([%w[EMB minilm 11111111 vALUes], %w[EMB minilm 22222222 BlOb]])
  end

  it 'does not combine long strings into a command outside the declared byte bound' do
    proxy = connect(length.merge(max_command_bytes: 400), chunk: 2)[:minilm]
    a = 'a' * 200
    b = 'b' * 200
    force(proxy, [a, '1', b, '2'])
    expect(commands).to eq([['EMB', 'minilm', a, '1'], ['EMB', 'minilm', b, '2']])
  end

  it 'leaves a byte-limited original request intact even if deduplication would make it fit' do
    text = 'z' * 200
    client = connect(dedupe.merge(max_command_bytes: 400), mode: false) do
      raise RedisClient::CommandError, 'command too large'
    end
    expect { client[:minilm][text, text] }.to raise_error(RedisClient::CommandError, /command too large/)
    expect(commands).to eq([['EMB', 'minilm', text, text]])
  end

  it 'deduplicates within and across calls, including a single-bulk result, without aliasing rows' do
    proxy = connect(dedupe)[:minilm]
    first = proxy['1', '1', '2']
    second = proxy['1']
    third = proxy['3', '3']
    expect([first.to_a, second.to_a, third.to_a]).to eq([[[1.0], [1.0], [2.0]], [1.0], [[3.0], [3.0]]])
    first[0][0] = 90
    expect([first[1], second.to_a]).to eq([[1.0], [1.0]])
    expect(commands).to eq([%w[EMB minilm 1 2], %w[EMB minilm 3]])
  end

  it 'maps explicitly null rows to every matching occurrence, without treating them as a short reply' do
    proxy = connect(dedupe) { [[1.0].pack('e'), nil] }[:minilm]
    expect(proxy['1', '2', '2'].to_a).to eq([[1.0], nil, nil])
    expect(commands).to eq([%w[EMB minilm 1 2]])
  end

  it 'fails closed on a short compact reply and counts the logical texts in the error' do
    proxy = connect(dedupe) { [[1.0].pack('e')] }[:minilm]
    item = proxy['1', '2', '1']
    expect { item.to_a }.to raise_error(Emb::ServerError, /3 text.*expected 2 reply entries, got 1/) do |error|
      expect(error.cause).to be_a(Emb::ShortReplyError)
    end
    expect(item.to_a).to eq([])
    expect(commands).to eq([%w[EMB minilm 1 2]])
  end

  it 'does not turn a short VALUES reply into a smaller successful batch' do
    proxy = connect(dedupe) { envelope('1') }[:minilm]
    expect { proxy['1', '2', '1', format: :values].to_a }
      .to raise_error(Emb::ServerError, /expected 2 reply entries, got 1/)
    expect(commands).to eq([%w[EMB minilm VALUES 1 2]])
  end

  it 'keeps duplicate positions past the server cap null, and sends oversized items alone without compacting' do
    proxy = connect(both.merge(max_texts: 2), chunk: 3) do |*, last|
      last == '4' ? [4.0].pack('e') : [[1.0].pack('e'), [2.0].pack('e'), nil]
    end[:minilm]
    over = proxy['1', '2', '1']
    next_item = proxy['4']
    expect([over.to_a, next_item.to_a]).to eq([[[1.0], [2.0], nil], [4.0]])
    expect(commands).to eq([%w[EMB minilm 1 2 1], %w[EMB minilm 4]])
  end

  it 'does not consult caller-owned eager strings or arrays after sending' do
    texts = [+'1', '2', '1']
    proxy = connect(dedupe, mode: false) do |_, _, *wire|
      texts.first.replace('3')
      texts.clear
      binary_reply(wire)
    end[:minilm]
    expect(proxy[texts]).to eq([[1.0], [2.0], [1.0]])
    expect(commands).to eq([%w[EMB minilm 1 2]])
  end

  it 'keeps eager binary and VALUES shapes and respects the original count before deduplication' do
    proxy = connect(dedupe, mode: false, chunk: 3) do |_, _, *texts|
      texts.first == 'VALUES' ? envelope(*texts.drop(1)) : binary_reply(texts)
    end[:minilm]
    expect(proxy['1', '1']).to eq([[1.0], [1.0]])
    expect(proxy[%w[3 3]]).to eq([[3.0], [3.0]])
    expect(proxy[%w[4 4], format: :values]).to eq(dtype: 'FLOAT', shape: [2, 1], values: [4.0, 4.0])
    expect(proxy['2', '2', '1', format: :values]).to eq(dtype: 'FLOAT', shape: [3, 1], values: [[2.0], [2.0], [1.0]])
    expect(proxy['1', '1', '1', '1']).to eq([[1.0], [1.0], [1.0], [1.0]])
    expect(commands).to eq([%w[EMB minilm 1], %w[EMB minilm 3], %w[EMB minilm VALUES 4],
                            %w[EMB minilm VALUES 2 1], %w[EMB minilm 1 1 1 1]])
  end

  it 'combines both options without losing VALUES rows or coalescing across commands' do
    proxy = connect(both) { |_, _, _, *texts| envelope(*texts) }[:minilm]
    values = %w[1111 2 3333 4].map { |text| proxy[text, text, format: :values] }
    expect(values.map(&:to_a)).to eq([[[1111.0], [1111.0]], [[2.0], [2.0]], [[3333.0], [3333.0]], [[4.0], [4.0]]])
    expect(commands).to eq([%w[EMB minilm VALUES 2 4], %w[EMB minilm VALUES 1111 3333]])
  end

  %i[multi batch].each do |mode|
    it "isolates the failed packed share and never resends it under #{mode}" do
      proxy = connect(both, mode: mode) do |_, _, *texts|
        raise RedisClient::ReadTimeoutError, 'too slow' if texts.include?('1111')

        binary_reply(texts)
      end[:minilm]
      first, second, third, fourth = %w[1111 2 3333 4].map { |text| proxy[text, text] }
      expect([second.to_a, fourth.to_a]).to eq([[[2.0], [2.0]], [[4.0], [4.0]]])
      [first, third, first].each do |item|
        expect { item.to_a }.to raise_error(Emb::ServerError, /4 text.*too slow/)
      end
      expect(commands).to contain_exactly(%w[EMB minilm 2 4], %w[EMB minilm 1111 3333])
    end
  end

  it 'rejects unsafe limits or blanket model opt-ins before sending a command' do
    expect { Emb.new(text_packing: length.merge(max_texts: 0)) }.to raise_error(ArgumentError, /max_texts/)
    expect { Emb.new(text_packing: length.merge(max_command_bytes: -1)) }.to raise_error(ArgumentError, /max_command/)
    expect { Emb.new(text_packing: dedupe.merge(deduplicate: true)) }.to raise_error(ArgumentError, /model names/)
  end
end
