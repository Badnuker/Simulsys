/**
 * Minimal offline WebAssembly module (41 bytes):
 * (module (func (export "add") (param i32 i32) (result i32) local.get 0 local.get 1 i32.add))
 *
 * Instantiated directly via WebAssembly.instantiate(WASM_ADD_BYTES) so it executes under
 * strict `connect-src 'none'` + `script-src <prefix> 'wasm-unsafe-eval'` CSP.
 */
export const WASM_ADD_BYTES = new Uint8Array([
  0x00, 0x61, 0x73, 0x6d, // \0asm magic
  0x01, 0x00, 0x00, 0x00, // version 1
  0x01, 0x07, 0x01, 0x60, 0x02, 0x7f, 0x7f, 0x01, 0x7f, // type section: (i32, i32) -> i32
  0x03, 0x02, 0x01, 0x00, // function section: func 0 -> type 0
  0x07, 0x07, 0x01, 0x03, 0x61, 0x64, 0x64, 0x00, 0x00, // export section: "add" -> func 0
  0x0a, 0x09, 0x01, 0x07, 0x00, 0x20, 0x00, 0x20, 0x01, 0x6a, 0x0b, // code section: local.get 0; local.get 1; i32.add; end
]);

/** Instantiates the offline WASM module and invokes exported `add(a, b)`. */
export async function runOfflineWasmAdd(a: number, b: number): Promise<number> {
  const { instance } = await WebAssembly.instantiate(WASM_ADD_BYTES);
  const add = instance.exports.add as (x: number, y: number) => number;
  return add(a, b);
}
