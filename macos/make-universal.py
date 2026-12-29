#!/usr/bin/env python3
"""Merge arm64+amd64 Mach-O into a universal (fat) binary, lipo-style."""
import struct, sys
def info(path):
    d=open(path,'rb').read()
    magic, = struct.unpack('<I', d[:4])
    assert magic == 0xfeedfacf, f"{path}: not 64-bit Mach-O"
    cputype, cpusub = struct.unpack('<ii', d[4:12])
    return d, cputype, cpusub
parts=[info(p) for p in sys.argv[1:3]]
align=14  # 2^14 = 16K, valid for arm64+amd64
off=8+20*len(parts)
entries=[]; blobs=[]
for d,ct,cs in parts:
    off=(off+(1<<align)-1)&~((1<<align)-1)
    entries.append((ct,cs,off,len(d))); blobs.append((off,d)); off+=len(d)
out=bytearray(off)
struct.pack_into('>II', out, 0, 0xcafebabe, len(parts))
for i,(ct,cs,o,sz) in enumerate(entries):
    struct.pack_into('>iiIII', out, 8+20*i, ct, cs, o, sz, align)
for o,d in blobs: out[o:o+len(d)]=d
open(sys.argv[3],'wb').write(out)
print("universal:", sys.argv[3], len(out))
