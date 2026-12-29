# Orbital supported Local LLM models (GGUF)

Download inside Orbital: Settings → Local LLM (size shown, consent, SHA-256 verified, resume).
Models are stored in `%LocalAppData%\Orbital\models` and survive uninstall/reinstall/update — no redownload; Orbital auto-detects and loads the selected model on first use.
You may also download manually from the links below and use **Add your own .gguf**, or place the file in that models folder.

| Model | Size | License | Direct GGUF download |
|---|---:|---|---|
| Qwen2.5 0.5B Instruct Q4_K_M | 0.49 GB | Apache-2.0 | [qwen2.5-0.5b-instruct-q4_k_m.gguf](https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/main/qwen2.5-0.5b-instruct-q4_k_m.gguf) |
| Qwen2.5 1.5B Instruct Q4_K_M | 1.12 GB | Apache-2.0 | [qwen2.5-1.5b-instruct-q4_k_m.gguf](https://huggingface.co/Qwen/Qwen2.5-1.5B-Instruct-GGUF/resolve/main/qwen2.5-1.5b-instruct-q4_k_m.gguf) |
| Qwen2.5 3B Instruct Q4_K_M | 2.10 GB | Qwen License | [qwen2.5-3b-instruct-q4_k_m.gguf](https://huggingface.co/Qwen/Qwen2.5-3B-Instruct-GGUF/resolve/main/qwen2.5-3b-instruct-q4_k_m.gguf) |
| Gemma 3 4B Instruct Q4_K_M | 2.49 GB | Gemma Terms | [gemma-3-4b-it-Q4_K_M.gguf](https://huggingface.co/ggml-org/gemma-3-4b-it-GGUF/resolve/main/gemma-3-4b-it-Q4_K_M.gguf) |
| Qwen2.5 7B Instruct Q4_K_M | 4.68 GB | Apache-2.0 | [Qwen2.5-7B-Instruct-Q4_K_M.gguf](https://huggingface.co/bartowski/Qwen2.5-7B-Instruct-GGUF/resolve/main/Qwen2.5-7B-Instruct-Q4_K_M.gguf) |
| Llama 3.1 8B Instruct Q4_K_M | 4.92 GB | Llama 3.1 Community | [Meta-Llama-3.1-8B-Instruct-Q4_K_M.gguf](https://huggingface.co/bartowski/Meta-Llama-3.1-8B-Instruct-GGUF/resolve/main/Meta-Llama-3.1-8B-Instruct-Q4_K_M.gguf) |
| Qwen2.5 14B Instruct Q4_K_M | 8.99 GB | Apache-2.0 | [Qwen2.5-14B-Instruct-Q4_K_M.gguf](https://huggingface.co/bartowski/Qwen2.5-14B-Instruct-GGUF/resolve/main/Qwen2.5-14B-Instruct-Q4_K_M.gguf) |

SHA-256 (verified by Orbital on download):

- `qwen2.5-0.5b-instruct-q4_k_m.gguf` — `74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db`
- `qwen2.5-1.5b-instruct-q4_k_m.gguf` — `6a1a2eb6d15622bf3c96857206351ba97e1af16c30d7a74ee38970e434e9407e`
- `qwen2.5-3b-instruct-q4_k_m.gguf` — `626b4a6678b86442240e33df819e00132d3ba7dddfe1cdc4fbb18e0a9615c62d`
- `gemma-3-4b-it-Q4_K_M.gguf` — `882e8d2db44dc554fb0ea5077cb7e4bc49e7342a1f0da57901c0802ea21a0863`
- `Qwen2.5-7B-Instruct-Q4_K_M.gguf` — `65b8fcd92af6b4fefa935c625d1ac27ea29dcb6ee14589c55a8f115ceaaa1423`
- `Meta-Llama-3.1-8B-Instruct-Q4_K_M.gguf` — `7b064f5842bf9532c91456deda288a1b672397a54fa729aa665952863033557c`
- `Qwen2.5-14B-Instruct-Q4_K_M.gguf` — `e47ad95dad6ff848b431053b375adb5d39321290ea2c638682577dafca87c008`

Any standard single-file `.gguf` chat model can also be added; catalog models are the tested/recommended set. Respect each model license.
