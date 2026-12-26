import "./globals.js"
import * as _ from "./wasm_exec.js";

import fs from "fs"

import { fileURLToPath } from 'url';
import { dirname, join } from 'path';

const __filename = fileURLToPath(import.meta.url);
const __dirname = dirname(__filename);

const go = new Go();
const f = fs.readFileSync(join(__dirname,"../graphjin.wasm"));
const inst = await WebAssembly.instantiate(f, go.importObject);
go.run(inst.instance);

export default async function(config, db) {
    if (!config || typeof config !== "object" || Array.isArray(config)) {
        throw new TypeError("Expected a sources configuration object")
    }
    const engine = await createGraphJin(JSON.stringify(config), db)
    if (engine instanceof Error) throw engine
    return engine
}
