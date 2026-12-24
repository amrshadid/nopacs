import datetime

from google.protobuf import timestamp_pb2 as _timestamp_pb2
from nopacs.v1 import search_pb2 as _search_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class DatasetMemberState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    DATASET_MEMBER_STATE_UNSPECIFIED: _ClassVar[DatasetMemberState]
    DATASET_MEMBER_STATE_CURRENT: _ClassVar[DatasetMemberState]
    DATASET_MEMBER_STATE_SUPERSEDED: _ClassVar[DatasetMemberState]
    DATASET_MEMBER_STATE_WITHDRAWN: _ClassVar[DatasetMemberState]
    DATASET_MEMBER_STATE_OFFLINE: _ClassVar[DatasetMemberState]
DATASET_MEMBER_STATE_UNSPECIFIED: DatasetMemberState
DATASET_MEMBER_STATE_CURRENT: DatasetMemberState
DATASET_MEMBER_STATE_SUPERSEDED: DatasetMemberState
DATASET_MEMBER_STATE_WITHDRAWN: DatasetMemberState
DATASET_MEMBER_STATE_OFFLINE: DatasetMemberState

class CreateDatasetRequest(_message.Message):
    __slots__ = ("tenant", "description", "search", "level", "uids", "idempotency_key")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    SEARCH_FIELD_NUMBER: _ClassVar[int]
    LEVEL_FIELD_NUMBER: _ClassVar[int]
    UIDS_FIELD_NUMBER: _ClassVar[int]
    IDEMPOTENCY_KEY_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    description: str
    search: str
    level: _search_pb2.SearchLevel
    uids: _containers.RepeatedScalarFieldContainer[str]
    idempotency_key: str
    def __init__(self, tenant: _Optional[str] = ..., description: _Optional[str] = ..., search: _Optional[str] = ..., level: _Optional[_Union[_search_pb2.SearchLevel, str]] = ..., uids: _Optional[_Iterable[str]] = ..., idempotency_key: _Optional[str] = ...) -> None: ...

class CreateDatasetResponse(_message.Message):
    __slots__ = ("dataset",)
    DATASET_FIELD_NUMBER: _ClassVar[int]
    dataset: Dataset
    def __init__(self, dataset: _Optional[_Union[Dataset, _Mapping]] = ...) -> None: ...

class Dataset(_message.Message):
    __slots__ = ("id", "create_time", "description", "members", "bytes", "digest", "key_id", "masked", "withheld")
    ID_FIELD_NUMBER: _ClassVar[int]
    CREATE_TIME_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    MEMBERS_FIELD_NUMBER: _ClassVar[int]
    BYTES_FIELD_NUMBER: _ClassVar[int]
    DIGEST_FIELD_NUMBER: _ClassVar[int]
    KEY_ID_FIELD_NUMBER: _ClassVar[int]
    MASKED_FIELD_NUMBER: _ClassVar[int]
    WITHHELD_FIELD_NUMBER: _ClassVar[int]
    id: str
    create_time: _timestamp_pb2.Timestamp
    description: str
    members: int
    bytes: int
    digest: str
    key_id: str
    masked: bool
    withheld: bool
    def __init__(self, id: _Optional[str] = ..., create_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., description: _Optional[str] = ..., members: _Optional[int] = ..., bytes: _Optional[int] = ..., digest: _Optional[str] = ..., key_id: _Optional[str] = ..., masked: _Optional[bool] = ..., withheld: _Optional[bool] = ...) -> None: ...

class DatasetMember(_message.Message):
    __slots__ = ("place", "sop_instance_uid", "series_uid", "study_uid", "patient_id", "revision", "sha256", "size", "profile")
    PLACE_FIELD_NUMBER: _ClassVar[int]
    SOP_INSTANCE_UID_FIELD_NUMBER: _ClassVar[int]
    SERIES_UID_FIELD_NUMBER: _ClassVar[int]
    STUDY_UID_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    REVISION_FIELD_NUMBER: _ClassVar[int]
    SHA256_FIELD_NUMBER: _ClassVar[int]
    SIZE_FIELD_NUMBER: _ClassVar[int]
    PROFILE_FIELD_NUMBER: _ClassVar[int]
    place: int
    sop_instance_uid: str
    series_uid: str
    study_uid: str
    patient_id: str
    revision: int
    sha256: str
    size: int
    profile: str
    def __init__(self, place: _Optional[int] = ..., sop_instance_uid: _Optional[str] = ..., series_uid: _Optional[str] = ..., study_uid: _Optional[str] = ..., patient_id: _Optional[str] = ..., revision: _Optional[int] = ..., sha256: _Optional[str] = ..., size: _Optional[int] = ..., profile: _Optional[str] = ...) -> None: ...

class GetDatasetRequest(_message.Message):
    __slots__ = ("tenant", "id")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ...) -> None: ...

class GetDatasetResponse(_message.Message):
    __slots__ = ("dataset",)
    DATASET_FIELD_NUMBER: _ClassVar[int]
    dataset: Dataset
    def __init__(self, dataset: _Optional[_Union[Dataset, _Mapping]] = ...) -> None: ...

class ListDatasetsRequest(_message.Message):
    __slots__ = ("tenant", "page_size", "page_token")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    page_size: int
    page_token: str
    def __init__(self, tenant: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListDatasetsResponse(_message.Message):
    __slots__ = ("datasets", "next_page_token")
    DATASETS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    datasets: _containers.RepeatedCompositeFieldContainer[Dataset]
    next_page_token: str
    def __init__(self, datasets: _Optional[_Iterable[_Union[Dataset, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class ListDatasetMembersRequest(_message.Message):
    __slots__ = ("tenant", "id", "page_size", "page_token")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    page_size: int
    page_token: str
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListDatasetMembersResponse(_message.Message):
    __slots__ = ("members", "next_page_token")
    MEMBERS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    members: _containers.RepeatedCompositeFieldContainer[DatasetMember]
    next_page_token: str
    def __init__(self, members: _Optional[_Iterable[_Union[DatasetMember, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class ResolveDatasetRequest(_message.Message):
    __slots__ = ("tenant", "id", "page_size", "page_token", "catalog_only")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    CATALOG_ONLY_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    page_size: int
    page_token: str
    catalog_only: bool
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., catalog_only: _Optional[bool] = ...) -> None: ...

class ResolvedDatasetMember(_message.Message):
    __slots__ = ("member", "state", "current_revision", "correction", "detail")
    MEMBER_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    CURRENT_REVISION_FIELD_NUMBER: _ClassVar[int]
    CORRECTION_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    member: DatasetMember
    state: DatasetMemberState
    current_revision: int
    correction: str
    detail: str
    def __init__(self, member: _Optional[_Union[DatasetMember, _Mapping]] = ..., state: _Optional[_Union[DatasetMemberState, str]] = ..., current_revision: _Optional[int] = ..., correction: _Optional[str] = ..., detail: _Optional[str] = ...) -> None: ...

class DatasetMemberCount(_message.Message):
    __slots__ = ("state", "members")
    STATE_FIELD_NUMBER: _ClassVar[int]
    MEMBERS_FIELD_NUMBER: _ClassVar[int]
    state: DatasetMemberState
    members: int
    def __init__(self, state: _Optional[_Union[DatasetMemberState, str]] = ..., members: _Optional[int] = ...) -> None: ...

class ResolveDatasetResponse(_message.Message):
    __slots__ = ("members", "counts", "next_page_token")
    MEMBERS_FIELD_NUMBER: _ClassVar[int]
    COUNTS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    members: _containers.RepeatedCompositeFieldContainer[ResolvedDatasetMember]
    counts: _containers.RepeatedCompositeFieldContainer[DatasetMemberCount]
    next_page_token: str
    def __init__(self, members: _Optional[_Iterable[_Union[ResolvedDatasetMember, _Mapping]]] = ..., counts: _Optional[_Iterable[_Union[DatasetMemberCount, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class DeleteDatasetRequest(_message.Message):
    __slots__ = ("tenant", "id")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ...) -> None: ...

class DeleteDatasetResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...
