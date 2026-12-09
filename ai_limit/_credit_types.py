"""Shared lightweight types for API credit collectors (breaks import cycles)."""
from __future__ import annotations

API_CREDIT_MAX_GRANTS = 256


class _CollectorError(Exception):
    def __init__(self, error_code: str, *, mismatch: bool = False):
        super().__init__(error_code)
        self.error_code = error_code
        self.mismatch = mismatch
