import datetime

from google.protobuf import duration_pb2 as _duration_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from nopacs.v1 import scope_pb2 as _scope_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class Role(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    ROLE_UNSPECIFIED: _ClassVar[Role]
    ROLE_READER: _ClassVar[Role]
    ROLE_WRITER: _ClassVar[Role]
    ROLE_OPERATOR: _ClassVar[Role]
    ROLE_ADMIN: _ClassVar[Role]
    ROLE_UPLOADER: _ClassVar[Role]

class KeyRequestState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    KEY_REQUEST_STATE_UNSPECIFIED: _ClassVar[KeyRequestState]
    KEY_REQUEST_STATE_PENDING: _ClassVar[KeyRequestState]
    KEY_REQUEST_STATE_APPROVED: _ClassVar[KeyRequestState]
    KEY_REQUEST_STATE_REFUSED: _ClassVar[KeyRequestState]
    KEY_REQUEST_STATE_EXPIRED: _ClassVar[KeyRequestState]

class BlockKind(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    BLOCK_KIND_UNSPECIFIED: _ClassVar[BlockKind]
    BLOCK_KIND_ADDRESS: _ClassVar[BlockKind]
    BLOCK_KIND_KEY: _ClassVar[BlockKind]
ROLE_UNSPECIFIED: Role
ROLE_READER: Role
ROLE_WRITER: Role
ROLE_OPERATOR: Role
ROLE_ADMIN: Role
ROLE_UPLOADER: Role
KEY_REQUEST_STATE_UNSPECIFIED: KeyRequestState
KEY_REQUEST_STATE_PENDING: KeyRequestState
KEY_REQUEST_STATE_APPROVED: KeyRequestState
KEY_REQUEST_STATE_REFUSED: KeyRequestState
KEY_REQUEST_STATE_EXPIRED: KeyRequestState
BLOCK_KIND_UNSPECIFIED: BlockKind
BLOCK_KIND_ADDRESS: BlockKind
BLOCK_KIND_KEY: BlockKind

class Key(_message.Message):
    __slots__ = ("id", "holder", "create_time", "expire_time", "last_use_time", "revoke_time", "networks", "client_cert_sha256", "last_use_address", "successor_id", "suspended", "suspend_time", "masked", "grants", "grants_cut")
    ID_FIELD_NUMBER: _ClassVar[int]
    HOLDER_FIELD_NUMBER: _ClassVar[int]
    CREATE_TIME_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_TIME_FIELD_NUMBER: _ClassVar[int]
    LAST_USE_TIME_FIELD_NUMBER: _ClassVar[int]
    REVOKE_TIME_FIELD_NUMBER: _ClassVar[int]
    NETWORKS_FIELD_NUMBER: _ClassVar[int]
    CLIENT_CERT_SHA256_FIELD_NUMBER: _ClassVar[int]
    LAST_USE_ADDRESS_FIELD_NUMBER: _ClassVar[int]
    SUCCESSOR_ID_FIELD_NUMBER: _ClassVar[int]
    SUSPENDED_FIELD_NUMBER: _ClassVar[int]
    SUSPEND_TIME_FIELD_NUMBER: _ClassVar[int]
    MASKED_FIELD_NUMBER: _ClassVar[int]
    GRANTS_FIELD_NUMBER: _ClassVar[int]
    GRANTS_CUT_FIELD_NUMBER: _ClassVar[int]
    id: str
    holder: str
    create_time: _timestamp_pb2.Timestamp
    expire_time: _timestamp_pb2.Timestamp
    last_use_time: _timestamp_pb2.Timestamp
    revoke_time: _timestamp_pb2.Timestamp
    networks: _containers.RepeatedScalarFieldContainer[str]
    client_cert_sha256: str
    last_use_address: str
    successor_id: str
    suspended: bool
    suspend_time: _timestamp_pb2.Timestamp
    masked: bool
    grants: _containers.RepeatedCompositeFieldContainer[Grant]
    grants_cut: bool
    def __init__(self, id: _Optional[str] = ..., holder: _Optional[str] = ..., create_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., expire_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., last_use_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., revoke_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., networks: _Optional[_Iterable[str]] = ..., client_cert_sha256: _Optional[str] = ..., last_use_address: _Optional[str] = ..., successor_id: _Optional[str] = ..., suspended: _Optional[bool] = ..., suspend_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., masked: _Optional[bool] = ..., grants: _Optional[_Iterable[_Union[Grant, _Mapping]]] = ..., grants_cut: _Optional[bool] = ...) -> None: ...

class Grant(_message.Message):
    __slots__ = ("key_id", "scope", "role")
    KEY_ID_FIELD_NUMBER: _ClassVar[int]
    SCOPE_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    key_id: str
    scope: _scope_pb2.Scope
    role: Role
    def __init__(self, key_id: _Optional[str] = ..., scope: _Optional[_Union[_scope_pb2.Scope, _Mapping]] = ..., role: _Optional[_Union[Role, str]] = ...) -> None: ...

class Principal(_message.Message):
    __slots__ = ("key", "local_operator", "grants")
    KEY_FIELD_NUMBER: _ClassVar[int]
    LOCAL_OPERATOR_FIELD_NUMBER: _ClassVar[int]
    GRANTS_FIELD_NUMBER: _ClassVar[int]
    key: Key
    local_operator: LocalOperator
    grants: _containers.RepeatedCompositeFieldContainer[Grant]
    def __init__(self, key: _Optional[_Union[Key, _Mapping]] = ..., local_operator: _Optional[_Union[LocalOperator, _Mapping]] = ..., grants: _Optional[_Iterable[_Union[Grant, _Mapping]]] = ...) -> None: ...

class LocalOperator(_message.Message):
    __slots__ = ("user_id",)
    USER_ID_FIELD_NUMBER: _ClassVar[int]
    user_id: str
    def __init__(self, user_id: _Optional[str] = ...) -> None: ...

class CreateKeyRequest(_message.Message):
    __slots__ = ("holder", "expire_after", "never_expire", "networks", "client_cert_sha256", "masked", "idempotency_key", "grants")
    HOLDER_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_AFTER_FIELD_NUMBER: _ClassVar[int]
    NEVER_EXPIRE_FIELD_NUMBER: _ClassVar[int]
    NETWORKS_FIELD_NUMBER: _ClassVar[int]
    CLIENT_CERT_SHA256_FIELD_NUMBER: _ClassVar[int]
    MASKED_FIELD_NUMBER: _ClassVar[int]
    IDEMPOTENCY_KEY_FIELD_NUMBER: _ClassVar[int]
    GRANTS_FIELD_NUMBER: _ClassVar[int]
    holder: str
    expire_after: _duration_pb2.Duration
    never_expire: bool
    networks: _containers.RepeatedScalarFieldContainer[str]
    client_cert_sha256: str
    masked: bool
    idempotency_key: str
    grants: _containers.RepeatedCompositeFieldContainer[Grant]
    def __init__(self, holder: _Optional[str] = ..., expire_after: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., never_expire: _Optional[bool] = ..., networks: _Optional[_Iterable[str]] = ..., client_cert_sha256: _Optional[str] = ..., masked: _Optional[bool] = ..., idempotency_key: _Optional[str] = ..., grants: _Optional[_Iterable[_Union[Grant, _Mapping]]] = ...) -> None: ...

class CreateKeyResponse(_message.Message):
    __slots__ = ("key", "secret")
    KEY_FIELD_NUMBER: _ClassVar[int]
    SECRET_FIELD_NUMBER: _ClassVar[int]
    key: Key
    secret: str
    def __init__(self, key: _Optional[_Union[Key, _Mapping]] = ..., secret: _Optional[str] = ...) -> None: ...

class GetKeyRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class GetKeyResponse(_message.Message):
    __slots__ = ("key",)
    KEY_FIELD_NUMBER: _ClassVar[int]
    key: Key
    def __init__(self, key: _Optional[_Union[Key, _Mapping]] = ...) -> None: ...

class ListKeysRequest(_message.Message):
    __slots__ = ("page_size", "page_token", "tenant", "id_prefix")
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_PREFIX_FIELD_NUMBER: _ClassVar[int]
    page_size: int
    page_token: str
    tenant: str
    id_prefix: str
    def __init__(self, page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., tenant: _Optional[str] = ..., id_prefix: _Optional[str] = ...) -> None: ...

class ListKeysResponse(_message.Message):
    __slots__ = ("keys", "next_page_token")
    KEYS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    keys: _containers.RepeatedCompositeFieldContainer[Key]
    next_page_token: str
    def __init__(self, keys: _Optional[_Iterable[_Union[Key, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class RevokeKeyRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class RevokeKeyResponse(_message.Message):
    __slots__ = ("key",)
    KEY_FIELD_NUMBER: _ClassVar[int]
    key: Key
    def __init__(self, key: _Optional[_Union[Key, _Mapping]] = ...) -> None: ...

class SetGrantRequest(_message.Message):
    __slots__ = ("key_id", "scope", "role")
    KEY_ID_FIELD_NUMBER: _ClassVar[int]
    SCOPE_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    key_id: str
    scope: _scope_pb2.Scope
    role: Role
    def __init__(self, key_id: _Optional[str] = ..., scope: _Optional[_Union[_scope_pb2.Scope, _Mapping]] = ..., role: _Optional[_Union[Role, str]] = ...) -> None: ...

class SetGrantResponse(_message.Message):
    __slots__ = ("grant", "previous_role")
    GRANT_FIELD_NUMBER: _ClassVar[int]
    PREVIOUS_ROLE_FIELD_NUMBER: _ClassVar[int]
    grant: Grant
    previous_role: Role
    def __init__(self, grant: _Optional[_Union[Grant, _Mapping]] = ..., previous_role: _Optional[_Union[Role, str]] = ...) -> None: ...

class ListGrantsRequest(_message.Message):
    __slots__ = ("key_id", "scope", "page_size", "page_token")
    KEY_ID_FIELD_NUMBER: _ClassVar[int]
    SCOPE_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    key_id: str
    scope: _scope_pb2.Scope
    page_size: int
    page_token: str
    def __init__(self, key_id: _Optional[str] = ..., scope: _Optional[_Union[_scope_pb2.Scope, _Mapping]] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListGrantsResponse(_message.Message):
    __slots__ = ("grants", "next_page_token")
    GRANTS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    grants: _containers.RepeatedCompositeFieldContainer[Grant]
    next_page_token: str
    def __init__(self, grants: _Optional[_Iterable[_Union[Grant, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class UnsetGrantRequest(_message.Message):
    __slots__ = ("key_id", "scope")
    KEY_ID_FIELD_NUMBER: _ClassVar[int]
    SCOPE_FIELD_NUMBER: _ClassVar[int]
    key_id: str
    scope: _scope_pb2.Scope
    def __init__(self, key_id: _Optional[str] = ..., scope: _Optional[_Union[_scope_pb2.Scope, _Mapping]] = ...) -> None: ...

class UnsetGrantResponse(_message.Message):
    __slots__ = ("previous_role",)
    PREVIOUS_ROLE_FIELD_NUMBER: _ClassVar[int]
    previous_role: Role
    def __init__(self, previous_role: _Optional[_Union[Role, str]] = ...) -> None: ...

class WhoAmIRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class WhoAmIResponse(_message.Message):
    __slots__ = ("principal", "server_version", "server_commit")
    PRINCIPAL_FIELD_NUMBER: _ClassVar[int]
    SERVER_VERSION_FIELD_NUMBER: _ClassVar[int]
    SERVER_COMMIT_FIELD_NUMBER: _ClassVar[int]
    principal: Principal
    server_version: str
    server_commit: str
    def __init__(self, principal: _Optional[_Union[Principal, _Mapping]] = ..., server_version: _Optional[str] = ..., server_commit: _Optional[str] = ...) -> None: ...

class RotateKeyRequest(_message.Message):
    __slots__ = ("id", "overlap")
    ID_FIELD_NUMBER: _ClassVar[int]
    OVERLAP_FIELD_NUMBER: _ClassVar[int]
    id: str
    overlap: _duration_pb2.Duration
    def __init__(self, id: _Optional[str] = ..., overlap: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ...) -> None: ...

class RotateKeyResponse(_message.Message):
    __slots__ = ("key", "secret", "rotated")
    KEY_FIELD_NUMBER: _ClassVar[int]
    SECRET_FIELD_NUMBER: _ClassVar[int]
    ROTATED_FIELD_NUMBER: _ClassVar[int]
    key: Key
    secret: str
    rotated: Key
    def __init__(self, key: _Optional[_Union[Key, _Mapping]] = ..., secret: _Optional[str] = ..., rotated: _Optional[_Union[Key, _Mapping]] = ...) -> None: ...

class ExtendKeyRequest(_message.Message):
    __slots__ = ("id", "expire_time")
    ID_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_TIME_FIELD_NUMBER: _ClassVar[int]
    id: str
    expire_time: _timestamp_pb2.Timestamp
    def __init__(self, id: _Optional[str] = ..., expire_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class ExtendKeyResponse(_message.Message):
    __slots__ = ("key",)
    KEY_FIELD_NUMBER: _ClassVar[int]
    key: Key
    def __init__(self, key: _Optional[_Union[Key, _Mapping]] = ...) -> None: ...

class SetKeyRulesRequest(_message.Message):
    __slots__ = ("id", "networks", "client_cert_sha256")
    ID_FIELD_NUMBER: _ClassVar[int]
    NETWORKS_FIELD_NUMBER: _ClassVar[int]
    CLIENT_CERT_SHA256_FIELD_NUMBER: _ClassVar[int]
    id: str
    networks: _containers.RepeatedScalarFieldContainer[str]
    client_cert_sha256: str
    def __init__(self, id: _Optional[str] = ..., networks: _Optional[_Iterable[str]] = ..., client_cert_sha256: _Optional[str] = ...) -> None: ...

class SetKeyRulesResponse(_message.Message):
    __slots__ = ("key",)
    KEY_FIELD_NUMBER: _ClassVar[int]
    key: Key
    def __init__(self, key: _Optional[_Union[Key, _Mapping]] = ...) -> None: ...

class ReinstateKeysRequest(_message.Message):
    __slots__ = ("key_ids", "all")
    KEY_IDS_FIELD_NUMBER: _ClassVar[int]
    ALL_FIELD_NUMBER: _ClassVar[int]
    key_ids: _containers.RepeatedScalarFieldContainer[str]
    all: bool
    def __init__(self, key_ids: _Optional[_Iterable[str]] = ..., all: _Optional[bool] = ...) -> None: ...

class ReinstateKeysResponse(_message.Message):
    __slots__ = ("keys", "reinstated")
    KEYS_FIELD_NUMBER: _ClassVar[int]
    REINSTATED_FIELD_NUMBER: _ClassVar[int]
    keys: _containers.RepeatedCompositeFieldContainer[Key]
    reinstated: int
    def __init__(self, keys: _Optional[_Iterable[_Union[Key, _Mapping]]] = ..., reinstated: _Optional[int] = ...) -> None: ...

class KeyRequest(_message.Message):
    __slots__ = ("id", "tenant", "holder", "role", "masked", "justification", "address", "create_time", "expire_time", "state", "wrong_codes", "decided_by", "decide_time", "reason")
    ID_FIELD_NUMBER: _ClassVar[int]
    TENANT_FIELD_NUMBER: _ClassVar[int]
    HOLDER_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    MASKED_FIELD_NUMBER: _ClassVar[int]
    JUSTIFICATION_FIELD_NUMBER: _ClassVar[int]
    ADDRESS_FIELD_NUMBER: _ClassVar[int]
    CREATE_TIME_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_TIME_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    WRONG_CODES_FIELD_NUMBER: _ClassVar[int]
    DECIDED_BY_FIELD_NUMBER: _ClassVar[int]
    DECIDE_TIME_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    id: str
    tenant: str
    holder: str
    role: Role
    masked: bool
    justification: str
    address: str
    create_time: _timestamp_pb2.Timestamp
    expire_time: _timestamp_pb2.Timestamp
    state: KeyRequestState
    wrong_codes: int
    decided_by: str
    decide_time: _timestamp_pb2.Timestamp
    reason: str
    def __init__(self, id: _Optional[str] = ..., tenant: _Optional[str] = ..., holder: _Optional[str] = ..., role: _Optional[_Union[Role, str]] = ..., masked: _Optional[bool] = ..., justification: _Optional[str] = ..., address: _Optional[str] = ..., create_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., expire_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., state: _Optional[_Union[KeyRequestState, str]] = ..., wrong_codes: _Optional[int] = ..., decided_by: _Optional[str] = ..., decide_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., reason: _Optional[str] = ...) -> None: ...

class RequestKeyRequest(_message.Message):
    __slots__ = ("tenant", "role", "holder", "masked", "justification", "hash")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    HOLDER_FIELD_NUMBER: _ClassVar[int]
    MASKED_FIELD_NUMBER: _ClassVar[int]
    JUSTIFICATION_FIELD_NUMBER: _ClassVar[int]
    HASH_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    role: Role
    holder: str
    masked: bool
    justification: str
    hash: bytes
    def __init__(self, tenant: _Optional[str] = ..., role: _Optional[_Union[Role, str]] = ..., holder: _Optional[str] = ..., masked: _Optional[bool] = ..., justification: _Optional[str] = ..., hash: _Optional[bytes] = ...) -> None: ...

class RequestKeyResponse(_message.Message):
    __slots__ = ("id", "code", "expire_time", "poll_interval")
    ID_FIELD_NUMBER: _ClassVar[int]
    CODE_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_TIME_FIELD_NUMBER: _ClassVar[int]
    POLL_INTERVAL_FIELD_NUMBER: _ClassVar[int]
    id: str
    code: str
    expire_time: _timestamp_pb2.Timestamp
    poll_interval: _duration_pb2.Duration
    def __init__(self, id: _Optional[str] = ..., code: _Optional[str] = ..., expire_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., poll_interval: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ...) -> None: ...

class KeyRequestStatusRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class KeyRequestStatusResponse(_message.Message):
    __slots__ = ("state", "code", "tenant", "role", "masked", "expire_time", "reason", "poll_interval")
    STATE_FIELD_NUMBER: _ClassVar[int]
    CODE_FIELD_NUMBER: _ClassVar[int]
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    MASKED_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_TIME_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    POLL_INTERVAL_FIELD_NUMBER: _ClassVar[int]
    state: KeyRequestState
    code: str
    tenant: str
    role: Role
    masked: bool
    expire_time: _timestamp_pb2.Timestamp
    reason: str
    poll_interval: _duration_pb2.Duration
    def __init__(self, state: _Optional[_Union[KeyRequestState, str]] = ..., code: _Optional[str] = ..., tenant: _Optional[str] = ..., role: _Optional[_Union[Role, str]] = ..., masked: _Optional[bool] = ..., expire_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., reason: _Optional[str] = ..., poll_interval: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ...) -> None: ...

class ListKeyRequestsRequest(_message.Message):
    __slots__ = ("state", "tenant", "page_size", "page_token")
    STATE_FIELD_NUMBER: _ClassVar[int]
    TENANT_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    state: KeyRequestState
    tenant: str
    page_size: int
    page_token: str
    def __init__(self, state: _Optional[_Union[KeyRequestState, str]] = ..., tenant: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListKeyRequestsResponse(_message.Message):
    __slots__ = ("key_requests", "next_page_token")
    KEY_REQUESTS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    key_requests: _containers.RepeatedCompositeFieldContainer[KeyRequest]
    next_page_token: str
    def __init__(self, key_requests: _Optional[_Iterable[_Union[KeyRequest, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class ApproveKeyRequestRequest(_message.Message):
    __slots__ = ("id", "code", "role", "expire_after", "masked", "holder", "networks", "client_cert_sha256")
    ID_FIELD_NUMBER: _ClassVar[int]
    CODE_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_AFTER_FIELD_NUMBER: _ClassVar[int]
    MASKED_FIELD_NUMBER: _ClassVar[int]
    HOLDER_FIELD_NUMBER: _ClassVar[int]
    NETWORKS_FIELD_NUMBER: _ClassVar[int]
    CLIENT_CERT_SHA256_FIELD_NUMBER: _ClassVar[int]
    id: str
    code: str
    role: Role
    expire_after: _duration_pb2.Duration
    masked: bool
    holder: str
    networks: _containers.RepeatedScalarFieldContainer[str]
    client_cert_sha256: str
    def __init__(self, id: _Optional[str] = ..., code: _Optional[str] = ..., role: _Optional[_Union[Role, str]] = ..., expire_after: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., masked: _Optional[bool] = ..., holder: _Optional[str] = ..., networks: _Optional[_Iterable[str]] = ..., client_cert_sha256: _Optional[str] = ...) -> None: ...

class ApproveKeyRequestResponse(_message.Message):
    __slots__ = ("key",)
    KEY_FIELD_NUMBER: _ClassVar[int]
    key: Key
    def __init__(self, key: _Optional[_Union[Key, _Mapping]] = ...) -> None: ...

class RefuseKeyRequestRequest(_message.Message):
    __slots__ = ("id", "all_pending", "tenant", "reason")
    ID_FIELD_NUMBER: _ClassVar[int]
    ALL_PENDING_FIELD_NUMBER: _ClassVar[int]
    TENANT_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    id: str
    all_pending: bool
    tenant: str
    reason: str
    def __init__(self, id: _Optional[str] = ..., all_pending: _Optional[bool] = ..., tenant: _Optional[str] = ..., reason: _Optional[str] = ...) -> None: ...

class RefuseKeyRequestResponse(_message.Message):
    __slots__ = ("refused",)
    REFUSED_FIELD_NUMBER: _ClassVar[int]
    refused: int
    def __init__(self, refused: _Optional[int] = ...) -> None: ...

class Block(_message.Message):
    __slots__ = ("kind", "address", "key_id", "blocked_time", "until_time")
    KIND_FIELD_NUMBER: _ClassVar[int]
    ADDRESS_FIELD_NUMBER: _ClassVar[int]
    KEY_ID_FIELD_NUMBER: _ClassVar[int]
    BLOCKED_TIME_FIELD_NUMBER: _ClassVar[int]
    UNTIL_TIME_FIELD_NUMBER: _ClassVar[int]
    kind: BlockKind
    address: str
    key_id: str
    blocked_time: _timestamp_pb2.Timestamp
    until_time: _timestamp_pb2.Timestamp
    def __init__(self, kind: _Optional[_Union[BlockKind, str]] = ..., address: _Optional[str] = ..., key_id: _Optional[str] = ..., blocked_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., until_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class ListBlocksRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class ListBlocksResponse(_message.Message):
    __slots__ = ("blocks", "total")
    BLOCKS_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    blocks: _containers.RepeatedCompositeFieldContainer[Block]
    total: int
    def __init__(self, blocks: _Optional[_Iterable[_Union[Block, _Mapping]]] = ..., total: _Optional[int] = ...) -> None: ...

class LiftBlockRequest(_message.Message):
    __slots__ = ("address", "key_id")
    ADDRESS_FIELD_NUMBER: _ClassVar[int]
    KEY_ID_FIELD_NUMBER: _ClassVar[int]
    address: str
    key_id: str
    def __init__(self, address: _Optional[str] = ..., key_id: _Optional[str] = ...) -> None: ...

class LiftBlockResponse(_message.Message):
    __slots__ = ("block",)
    BLOCK_FIELD_NUMBER: _ClassVar[int]
    block: Block
    def __init__(self, block: _Optional[_Union[Block, _Mapping]] = ...) -> None: ...
