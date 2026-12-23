# /// script
# requires-python = ">=3.11"
# dependencies = ["onnx==1.22.0", "onnxruntime==1.27.0", "numpy", "sympy"]
# ///
"""Export a separate, fused FP32 MiniLM graph with masked mean pooling for EMB."""

import argparse
import hashlib
from pathlib import Path

import numpy as np
import onnx
import onnxruntime as ort
from onnx import TensorProto, helper
from onnxruntime.transformers.fusion_options import FusionOptions
from onnxruntime.transformers.optimizer import optimize_model

# The head count, output and opset below belong to this exact Xenova export.
MINILM_SHA256 = "759c3cd2b7fe7e93933ad23c4c9181b7396442a2ed746ec7c1d46192c469c46e"


def optimize(source):
    options = FusionOptions("bert")
    # A length alone cannot represent left padding or holes in a mask.
    options.use_raw_attention_mask()
    result = optimize_model(
        str(source), model_type="bert", num_heads=12, hidden_size=384,
        optimization_options=options, opt_level=0, use_gpu=True,
    )
    if result.get_fused_operator_statistics().get("Attention") != 6:
        raise ValueError("expected six fused attention layers")
    # We validate in memory, before the optimizer's file writer would add
    # the domain import and sort the newly inserted fused operators.
    result.topological_sort(is_deterministic=True)
    model = result.model
    model.opset_import.append(helper.make_opsetid("com.microsoft", 1))
    graph = model.graph
    hidden = graph.output.pop().name
    # Opset 11. Count nonzero positions, not mask values. Where excludes
    # masked NaNs; the denominator of an empty row must never be zero.
    graph.initializer.extend([
        helper.make_tensor("pool_zero", TensorProto.FLOAT, [], [0.0]),
        helper.make_tensor("pool_one", TensorProto.FLOAT, [], [1.0]),
    ])
    graph.node.extend([
        helper.make_node("Cast", ["attention_mask"], ["valid"], to=TensorProto.BOOL),
        helper.make_node("Cast", ["valid"], ["weights"], to=TensorProto.FLOAT),
        helper.make_node("ReduceSum", ["weights"], ["count"], axes=[1], keepdims=1),
        helper.make_node("Max", ["count", "pool_one"], ["divisor"]),
        helper.make_node("Unsqueeze", ["valid"], ["condition"], axes=[2]),
        helper.make_node("Where", ["condition", hidden, "pool_zero"], ["selected"]),
        helper.make_node("ReduceSum", ["selected"], ["total"], axes=[1], keepdims=0),
        helper.make_node("Div", ["total", "divisor"], ["sentence_embedding"]),
    ])
    graph.output.append(helper.make_tensor_value_info("sentence_embedding", TensorProto.FLOAT, ["batch_size", 384]))
    onnx.checker.check_model(model)
    return model


def verify(source, model):
    # Verify before writing, without requiring a CUDA installation. Compare
    # unnormalized vectors so normalization cannot hide a wrong divisor.
    options = ort.SessionOptions()
    options.intra_op_num_threads = 2
    sessions = [ort.InferenceSession(m, options, providers=["CPUExecutionProvider"])
                for m in (str(source), model.SerializeToString())]
    rng = np.random.default_rng(809)
    for width in (3, 44, 127, 128):
        ids = rng.integers(101, 14000, (5, width), dtype=np.int64)
        mask = np.ones_like(ids)
        mask[1, 3:] = 0
        mask[2, :2] = 0
        mask[3, 1::2] = 0
        mask[4] = 0
        inputs = dict(input_ids=ids, attention_mask=mask, token_type_ids=np.zeros_like(ids))
        hidden, pooled = [s.run(None, inputs)[0] for s in sessions]
        total = np.where(mask[:, :, None], hidden, 0).sum(axis=1)
        expected = total / mask.sum(axis=1, keepdims=True).clip(min=1)
        np.testing.assert_allclose(pooled, expected, atol=1e-4, rtol=0, equal_nan=False)
        np.testing.assert_array_equal(pooled[4], 0)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source", type=Path)
    parser.add_argument("destination", type=Path)
    args = parser.parse_args()
    if args.destination.exists():
        parser.error("destination must be a new file")
    with args.source.open("rb") as f:
        if hashlib.file_digest(f, "sha256").hexdigest() != MINILM_SHA256:
            parser.error("expected the FP32 Xenova/all-MiniLM-L6-v2 model from just download-model")
    model = optimize(args.source)
    verify(args.source, model)
    with args.destination.open("xb") as f:
        onnx.save(model, f)


if __name__ == "__main__":
    main()
