"""Portable v1 contract objects. No model or provider dependency."""
from dataclasses import asdict, dataclass
import hashlib
import json
from typing import Tuple


def canonical(value):
    return json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(",", ":"), allow_nan=False)


def digest(value):
    return hashlib.sha256(canonical(value).encode("utf-8")).hexdigest()


class Rejected(Exception):
    """The sink guarantees no effect occurred for this rejected attempt."""
    def __init__(self, code):
        self.code = code
        super().__init__(code)


class Uncertain(Exception):
    """The caller cannot establish whether an effect occurred."""


@dataclass(frozen=True)
class Observation:
    adapter_id: str
    source_epoch: int
    key: str
    version: int
    digest: str
    exists: bool
    kind: str = "value"

    @classmethod
    def from_dict(cls, value):
        return cls(**value)


@dataclass(frozen=True)
class Contract:
    action_id: str
    adapter_id: str
    target: str
    payload: str
    observations: Tuple[Observation, ...]
    authority_epoch: int
    tool_version: str = "v1"
    schema: int = 1

    def to_dict(self):
        return asdict(self)

    @property
    def fingerprint(self):
        return digest(self.to_dict())

    @classmethod
    def from_dict(cls, value):
        data = dict(value)
        data["observations"] = tuple(Observation.from_dict(x) for x in data["observations"])
        return cls(**data)

    def validate(self):
        if type(self.schema) is not int or self.schema != 1:
            raise Rejected("invalid_contract")
        if any(not isinstance(v, str) or not v or len(v) > 1024 for v in
               (self.action_id, self.adapter_id, self.target, self.tool_version)):
            raise Rejected("invalid_contract")
        if type(self.authority_epoch) is not int or self.authority_epoch < 0:
            raise Rejected("invalid_authority_epoch")
        if not isinstance(self.payload, str) or not self.observations:
            raise Rejected("invalid_contract")
        if len(self.payload.encode("utf-8")) > 1024 * 1024 or len(self.observations) > 1024:
            raise Rejected("contract_budget_exceeded")
        for o in self.observations:
            if (not isinstance(o, Observation) or o.kind not in ("value", "listing")
                    or not isinstance(o.key, str) or type(o.exists) is not bool
                    or type(o.source_epoch) is not int or o.source_epoch < 0
                    or type(o.version) is not int or o.version < 0
                    or not isinstance(o.digest, str) or len(o.digest) != 64
                    or any(c not in "0123456789abcdef" for c in o.digest)):
                raise Rejected("invalid_observation")
        keys = [(o.kind, o.key) for o in self.observations]
        if len(set(keys)) != len(keys):
            raise Rejected("duplicate_observation")
        if any(o.adapter_id != self.adapter_id for o in self.observations):
            raise Rejected("cross_owner_unsupported")
        if ("value", self.target) not in keys:
            raise Rejected("target_observation_missing")


@dataclass(frozen=True)
class Receipt:
    action_id: str
    contract_digest: str
    status: str
    target: str
    payload_digest: str
    operation_id: str

    def to_dict(self):
        return asdict(self)

    @classmethod
    def from_dict(cls, value):
        return cls(**value)

    def verify(self, contract):
        if (self.action_id != contract.action_id or self.contract_digest != contract.fingerprint
                or self.target != contract.target or self.payload_digest != digest(contract.payload)
                or self.status != "verified" or not self.operation_id):
            raise Uncertain("receipt_mismatch")
