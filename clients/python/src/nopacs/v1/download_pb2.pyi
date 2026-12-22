import datetime

from google.protobuf import duration_pb2 as _duration_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class PackageFormat(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    PACKAGE_FORMAT_UNSPECIFIED: _ClassVar[PackageFormat]
    PACKAGE_FORMAT_TAR: _ClassVar[PackageFormat]
    PACKAGE_FORMAT_ZIP: _ClassVar[PackageFormat]

class PackageLayout(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    PACKAGE_LAYOUT_UNSPECIFIED: _ClassVar[PackageLayout]
    PACKAGE_LAYOUT_PLAIN: _ClassVar[PackageLayout]
    PACKAGE_LAYOUT_BAGIT: _ClassVar[PackageLayout]
    PACKAGE_LAYOUT_MEDIA: _ClassVar[PackageLayout]

class PackageMetadata(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    PACKAGE_METADATA_UNSPECIFIED: _ClassVar[PackageMetadata]
    PACKAGE_METADATA_NONE: _ClassVar[PackageMetadata]
    PACKAGE_METADATA_CSV: _ClassVar[PackageMetadata]
    PACKAGE_METADATA_JSONL: _ClassVar[PackageMetadata]

class PackageState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    PACKAGE_STATE_UNSPECIFIED: _ClassVar[PackageState]
    PACKAGE_STATE_READY: _ClassVar[PackageState]
    PACKAGE_STATE_PREPARING: _ClassVar[PackageState]
    PACKAGE_STATE_GONE: _ClassVar[PackageState]
PACKAGE_FORMAT_UNSPECIFIED: PackageFormat
PACKAGE_FORMAT_TAR: PackageFormat
PACKAGE_FORMAT_ZIP: PackageFormat
PACKAGE_LAYOUT_UNSPECIFIED: PackageLayout
PACKAGE_LAYOUT_PLAIN: PackageLayout
PACKAGE_LAYOUT_BAGIT: PackageLayout
PACKAGE_LAYOUT_MEDIA: PackageLayout
PACKAGE_METADATA_UNSPECIFIED: PackageMetadata
PACKAGE_METADATA_NONE: PackageMetadata
PACKAGE_METADATA_CSV: PackageMetadata
PACKAGE_METADATA_JSONL: PackageMetadata
PACKAGE_STATE_UNSPECIFIED: PackageState
PACKAGE_STATE_READY: PackageState
PACKAGE_STATE_PREPARING: PackageState
PACKAGE_STATE_GONE: PackageState

class CreatePackageRequest(_message.Message):
    __slots__ = ("tenant", "references", "exclude", "search", "format", "layout", "path_template", "part_bytes", "lifetime", "description", "transfer_syntax", "metadata", "dataset")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    REFERENCES_FIELD_NUMBER: _ClassVar[int]
    EXCLUDE_FIELD_NUMBER: _ClassVar[int]
    SEARCH_FIELD_NUMBER: _ClassVar[int]
    FORMAT_FIELD_NUMBER: _ClassVar[int]
    LAYOUT_FIELD_NUMBER: _ClassVar[int]
    PATH_TEMPLATE_FIELD_NUMBER: _ClassVar[int]
    PART_BYTES_FIELD_NUMBER: _ClassVar[int]
    LIFETIME_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    TRANSFER_SYNTAX_FIELD_NUMBER: _ClassVar[int]
    METADATA_FIELD_NUMBER: _ClassVar[int]
    DATASET_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    references: _containers.RepeatedScalarFieldContainer[str]
    exclude: _containers.RepeatedScalarFieldContainer[str]
    search: str
    format: PackageFormat
    layout: PackageLayout
    path_template: str
    part_bytes: int
    lifetime: _duration_pb2.Duration
    description: str
    transfer_syntax: str
    metadata: PackageMetadata
    dataset: str
    def __init__(self, tenant: _Optional[str] = ..., references: _Optional[_Iterable[str]] = ..., exclude: _Optional[_Iterable[str]] = ..., search: _Optional[str] = ..., format: _Optional[_Union[PackageFormat, str]] = ..., layout: _Optional[_Union[PackageLayout, str]] = ..., path_template: _Optional[str] = ..., part_bytes: _Optional[int] = ..., lifetime: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., description: _Optional[str] = ..., transfer_syntax: _Optional[str] = ..., metadata: _Optional[_Union[PackageMetadata, str]] = ..., dataset: _Optional[str] = ...) -> None: ...

class PlanPackageRequest(_message.Message):
    __slots__ = ("tenant", "references", "exclude", "search", "format", "layout", "path_template", "part_bytes", "lifetime", "description", "transfer_syntax", "metadata", "dataset")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    REFERENCES_FIELD_NUMBER: _ClassVar[int]
    EXCLUDE_FIELD_NUMBER: _ClassVar[int]
    SEARCH_FIELD_NUMBER: _ClassVar[int]
    FORMAT_FIELD_NUMBER: _ClassVar[int]
    LAYOUT_FIELD_NUMBER: _ClassVar[int]
    PATH_TEMPLATE_FIELD_NUMBER: _ClassVar[int]
    PART_BYTES_FIELD_NUMBER: _ClassVar[int]
    LIFETIME_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    TRANSFER_SYNTAX_FIELD_NUMBER: _ClassVar[int]
    METADATA_FIELD_NUMBER: _ClassVar[int]
    DATASET_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    references: _containers.RepeatedScalarFieldContainer[str]
    exclude: _containers.RepeatedScalarFieldContainer[str]
    search: str
    format: PackageFormat
    layout: PackageLayout
    path_template: str
    part_bytes: int
    lifetime: _duration_pb2.Duration
    description: str
    transfer_syntax: str
    metadata: PackageMetadata
    dataset: str
    def __init__(self, tenant: _Optional[str] = ..., references: _Optional[_Iterable[str]] = ..., exclude: _Optional[_Iterable[str]] = ..., search: _Optional[str] = ..., format: _Optional[_Union[PackageFormat, str]] = ..., layout: _Optional[_Union[PackageLayout, str]] = ..., path_template: _Optional[str] = ..., part_bytes: _Optional[int] = ..., lifetime: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., description: _Optional[str] = ..., transfer_syntax: _Optional[str] = ..., metadata: _Optional[_Union[PackageMetadata, str]] = ..., dataset: _Optional[str] = ...) -> None: ...

class PackageLeftOut(_message.Message):
    __slots__ = ("reference", "reason")
    REFERENCE_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    reference: str
    reason: str
    def __init__(self, reference: _Optional[str] = ..., reason: _Optional[str] = ...) -> None: ...

class DownloadPackage(_message.Message):
    __slots__ = ("id", "state", "create_time", "expire_time", "revoke_time", "format", "layout", "path_template", "part_bytes", "files", "bytes", "parts", "description", "gone_reason", "key_id", "masked", "left_out", "metadata")
    ID_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    CREATE_TIME_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_TIME_FIELD_NUMBER: _ClassVar[int]
    REVOKE_TIME_FIELD_NUMBER: _ClassVar[int]
    FORMAT_FIELD_NUMBER: _ClassVar[int]
    LAYOUT_FIELD_NUMBER: _ClassVar[int]
    PATH_TEMPLATE_FIELD_NUMBER: _ClassVar[int]
    PART_BYTES_FIELD_NUMBER: _ClassVar[int]
    FILES_FIELD_NUMBER: _ClassVar[int]
    BYTES_FIELD_NUMBER: _ClassVar[int]
    PARTS_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    GONE_REASON_FIELD_NUMBER: _ClassVar[int]
    KEY_ID_FIELD_NUMBER: _ClassVar[int]
    MASKED_FIELD_NUMBER: _ClassVar[int]
    LEFT_OUT_FIELD_NUMBER: _ClassVar[int]
    METADATA_FIELD_NUMBER: _ClassVar[int]
    id: str
    state: PackageState
    create_time: _timestamp_pb2.Timestamp
    expire_time: _timestamp_pb2.Timestamp
    revoke_time: _timestamp_pb2.Timestamp
    format: PackageFormat
    layout: PackageLayout
    path_template: str
    part_bytes: int
    files: int
    bytes: int
    parts: int
    description: str
    gone_reason: str
    key_id: str
    masked: bool
    left_out: _containers.RepeatedCompositeFieldContainer[PackageLeftOut]
    metadata: PackageMetadata
    def __init__(self, id: _Optional[str] = ..., state: _Optional[_Union[PackageState, str]] = ..., create_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., expire_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., revoke_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., format: _Optional[_Union[PackageFormat, str]] = ..., layout: _Optional[_Union[PackageLayout, str]] = ..., path_template: _Optional[str] = ..., part_bytes: _Optional[int] = ..., files: _Optional[int] = ..., bytes: _Optional[int] = ..., parts: _Optional[int] = ..., description: _Optional[str] = ..., gone_reason: _Optional[str] = ..., key_id: _Optional[str] = ..., masked: _Optional[bool] = ..., left_out: _Optional[_Iterable[_Union[PackageLeftOut, _Mapping]]] = ..., metadata: _Optional[_Union[PackageMetadata, str]] = ...) -> None: ...

class PackagePart(_message.Message):
    __slots__ = ("number", "url", "files", "archive_bytes")
    NUMBER_FIELD_NUMBER: _ClassVar[int]
    URL_FIELD_NUMBER: _ClassVar[int]
    FILES_FIELD_NUMBER: _ClassVar[int]
    ARCHIVE_BYTES_FIELD_NUMBER: _ClassVar[int]
    number: int
    url: str
    files: int
    archive_bytes: int
    def __init__(self, number: _Optional[int] = ..., url: _Optional[str] = ..., files: _Optional[int] = ..., archive_bytes: _Optional[int] = ...) -> None: ...

class CreatePackageResponse(_message.Message):
    __slots__ = ("package", "token", "parts")
    PACKAGE_FIELD_NUMBER: _ClassVar[int]
    TOKEN_FIELD_NUMBER: _ClassVar[int]
    PARTS_FIELD_NUMBER: _ClassVar[int]
    package: DownloadPackage
    token: str
    parts: _containers.RepeatedCompositeFieldContainer[PackagePart]
    def __init__(self, package: _Optional[_Union[DownloadPackage, _Mapping]] = ..., token: _Optional[str] = ..., parts: _Optional[_Iterable[_Union[PackagePart, _Mapping]]] = ...) -> None: ...

class PlanPackageResponse(_message.Message):
    __slots__ = ("package", "parts")
    PACKAGE_FIELD_NUMBER: _ClassVar[int]
    PARTS_FIELD_NUMBER: _ClassVar[int]
    package: DownloadPackage
    parts: _containers.RepeatedCompositeFieldContainer[PackagePart]
    def __init__(self, package: _Optional[_Union[DownloadPackage, _Mapping]] = ..., parts: _Optional[_Iterable[_Union[PackagePart, _Mapping]]] = ...) -> None: ...

class GetPackageRequest(_message.Message):
    __slots__ = ("tenant", "id")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ...) -> None: ...

class GetPackageResponse(_message.Message):
    __slots__ = ("package",)
    PACKAGE_FIELD_NUMBER: _ClassVar[int]
    package: DownloadPackage
    def __init__(self, package: _Optional[_Union[DownloadPackage, _Mapping]] = ...) -> None: ...

class ListPackagesRequest(_message.Message):
    __slots__ = ("tenant", "key_id", "state", "include_expired", "page_size", "page_token")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    KEY_ID_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    INCLUDE_EXPIRED_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    key_id: str
    state: PackageState
    include_expired: bool
    page_size: int
    page_token: str
    def __init__(self, tenant: _Optional[str] = ..., key_id: _Optional[str] = ..., state: _Optional[_Union[PackageState, str]] = ..., include_expired: _Optional[bool] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListPackagesResponse(_message.Message):
    __slots__ = ("packages", "next_page_token")
    PACKAGES_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    packages: _containers.RepeatedCompositeFieldContainer[DownloadPackage]
    next_page_token: str
    def __init__(self, packages: _Optional[_Iterable[_Union[DownloadPackage, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class RevokePackageRequest(_message.Message):
    __slots__ = ("tenant", "id")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ...) -> None: ...

class RevokePackageResponse(_message.Message):
    __slots__ = ("package",)
    PACKAGE_FIELD_NUMBER: _ClassVar[int]
    package: DownloadPackage
    def __init__(self, package: _Optional[_Union[DownloadPackage, _Mapping]] = ...) -> None: ...

class DownloadChanged(_message.Message):
    __slots__ = ("package_id", "files", "bytes", "parts", "counts_withheld")
    PACKAGE_ID_FIELD_NUMBER: _ClassVar[int]
    FILES_FIELD_NUMBER: _ClassVar[int]
    BYTES_FIELD_NUMBER: _ClassVar[int]
    PARTS_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    package_id: str
    files: int
    bytes: int
    parts: int
    counts_withheld: bool
    def __init__(self, package_id: _Optional[str] = ..., files: _Optional[int] = ..., bytes: _Optional[int] = ..., parts: _Optional[int] = ..., counts_withheld: _Optional[bool] = ...) -> None: ...
