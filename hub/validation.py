"""Shared request validation. No user input becomes a command or path."""

import re


class UserError(Exception):
    pass


def check(condition, message):
    if not condition:
        raise UserError(message)


def integer(value):
    check(type(value) is int and 0 < value < 2**53, "编号无效")
    return value


def string(value, size, required=True):
    check(
        isinstance(value, str)
        and len(value) <= size
        and "\x00" not in value
        and not re.search(r"[\x01-\x08\x0b\x0c\x0e-\x1f\x7f-\x9f\ud800-\udfff]", value),
        "文本格式或长度不符合要求",
    )
    check(not required or value.strip(), "请输入内容")
    return value
