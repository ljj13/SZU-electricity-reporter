"""同目录写入、同步并替换，避免截断已有文件。"""
import os
from pathlib import Path
from tempfile import NamedTemporaryFile


def write_bytes(path: Path, data: bytes):
    tmp = NamedTemporaryFile(dir=path.parent, prefix=f'.{path.name}.',
                             suffix='.tmp', delete=False)
    try:
        with tmp:
            tmp.write(data)
            tmp.flush()
            os.fsync(tmp.fileno())
        os.replace(tmp.name, path)
    finally:
        Path(tmp.name).unlink(missing_ok=True)


def write_text(path: Path, text: str):
    write_bytes(path, text.encode('utf-8'))
