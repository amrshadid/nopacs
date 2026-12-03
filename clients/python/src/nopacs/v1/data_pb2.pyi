import datetime

from google.protobuf import duration_pb2 as _duration_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class MakeLinksRequest(_message.Message):
    __slots__ = ("tenant", "patient_label", "study_label", "series_label", "instance_id", "lifetime", "page_size", "page_token", "id")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    SERIES_LABEL_FIELD_NUMBER: _ClassVar[int]
    INSTANCE_ID_FIELD_NUMBER: _ClassVar[int]
    LIFETIME_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    patient_label: str
    study_label: str
    series_label: str
    instance_id: str
    lifetime: _duration_pb2.Duration
    page_size: int
    page_token: str
    id: str
    def __init__(self, tenant: _Optional[str] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., series_label: _Optional[str] = ..., instance_id: _Optional[str] = ..., lifetime: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., id: _Optional[str] = ...) -> None: ...

class DownloadLink(_message.Message):
    __slots__ = ("instance_id", "url", "length", "sha256", "direct")
    INSTANCE_ID_FIELD_NUMBER: _ClassVar[int]
    URL_FIELD_NUMBER: _ClassVar[int]
    LENGTH_FIELD_NUMBER: _ClassVar[int]
    SHA256_FIELD_NUMBER: _ClassVar[int]
    DIRECT_FIELD_NUMBER: _ClassVar[int]
    instance_id: str
    url: str
    length: int
    sha256: str
    direct: bool
    def __init__(self, instance_id: _Optional[str] = ..., url: _Optional[str] = ..., length: _Optional[int] = ..., sha256: _Optional[str] = ..., direct: _Optional[bool] = ...) -> None: ...

class MakeLinksResponse(_message.Message):
    __slots__ = ("links", "expire_time", "next_page_token")
    LINKS_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_TIME_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    links: _containers.RepeatedCompositeFieldContainer[DownloadLink]
    expire_time: _timestamp_pb2.Timestamp
    next_page_token: str
    def __init__(self, links: _Optional[_Iterable[_Union[DownloadLink, _Mapping]]] = ..., expire_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class SeriesMarker(_message.Message):
    __slots__ = ("patient_label", "study_label", "series_label", "manifest_sha256", "instance_count", "series_id", "study_id", "patient_id")
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    SERIES_LABEL_FIELD_NUMBER: _ClassVar[int]
    MANIFEST_SHA256_FIELD_NUMBER: _ClassVar[int]
    INSTANCE_COUNT_FIELD_NUMBER: _ClassVar[int]
    SERIES_ID_FIELD_NUMBER: _ClassVar[int]
    STUDY_ID_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    patient_label: str
    study_label: str
    series_label: str
    manifest_sha256: str
    instance_count: int
    series_id: str
    study_id: str
    patient_id: str
    def __init__(self, patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., series_label: _Optional[str] = ..., manifest_sha256: _Optional[str] = ..., instance_count: _Optional[int] = ..., series_id: _Optional[str] = ..., study_id: _Optional[str] = ..., patient_id: _Optional[str] = ...) -> None: ...

class ArchivedFile(_message.Message):
    __slots__ = ("instance_id", "sop_instance_uid", "patient_label", "study_label", "series_label", "key", "offset", "length", "sha256", "revision")
    INSTANCE_ID_FIELD_NUMBER: _ClassVar[int]
    SOP_INSTANCE_UID_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    SERIES_LABEL_FIELD_NUMBER: _ClassVar[int]
    KEY_FIELD_NUMBER: _ClassVar[int]
    OFFSET_FIELD_NUMBER: _ClassVar[int]
    LENGTH_FIELD_NUMBER: _ClassVar[int]
    SHA256_FIELD_NUMBER: _ClassVar[int]
    REVISION_FIELD_NUMBER: _ClassVar[int]
    instance_id: str
    sop_instance_uid: str
    patient_label: str
    study_label: str
    series_label: str
    key: str
    offset: int
    length: int
    sha256: str
    revision: int
    def __init__(self, instance_id: _Optional[str] = ..., sop_instance_uid: _Optional[str] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., series_label: _Optional[str] = ..., key: _Optional[str] = ..., offset: _Optional[int] = ..., length: _Optional[int] = ..., sha256: _Optional[str] = ..., revision: _Optional[int] = ...) -> None: ...

class FileChunk(_message.Message):
    __slots__ = ("offset", "data")
    OFFSET_FIELD_NUMBER: _ClassVar[int]
    DATA_FIELD_NUMBER: _ClassVar[int]
    offset: int
    data: bytes
    def __init__(self, offset: _Optional[int] = ..., data: _Optional[bytes] = ...) -> None: ...

class ReadPosition(_message.Message):
    __slots__ = ("study_label", "series_label", "instance_id")
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    SERIES_LABEL_FIELD_NUMBER: _ClassVar[int]
    INSTANCE_ID_FIELD_NUMBER: _ClassVar[int]
    study_label: str
    series_label: str
    instance_id: str
    def __init__(self, study_label: _Optional[str] = ..., series_label: _Optional[str] = ..., instance_id: _Optional[str] = ...) -> None: ...

class ReadFilesRequest(_message.Message):
    __slots__ = ("tenant", "patient_label", "study_label", "series_label", "instance_id", "start_after", "announce_only", "id")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    SERIES_LABEL_FIELD_NUMBER: _ClassVar[int]
    INSTANCE_ID_FIELD_NUMBER: _ClassVar[int]
    START_AFTER_FIELD_NUMBER: _ClassVar[int]
    ANNOUNCE_ONLY_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    patient_label: str
    study_label: str
    series_label: str
    instance_id: str
    start_after: ReadPosition
    announce_only: bool
    id: str
    def __init__(self, tenant: _Optional[str] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., series_label: _Optional[str] = ..., instance_id: _Optional[str] = ..., start_after: _Optional[_Union[ReadPosition, _Mapping]] = ..., announce_only: _Optional[bool] = ..., id: _Optional[str] = ...) -> None: ...

class ReadFilesResponse(_message.Message):
    __slots__ = ("file", "chunk", "series")
    FILE_FIELD_NUMBER: _ClassVar[int]
    CHUNK_FIELD_NUMBER: _ClassVar[int]
    SERIES_FIELD_NUMBER: _ClassVar[int]
    file: ArchivedFile
    chunk: FileChunk
    series: SeriesMarker
    def __init__(self, file: _Optional[_Union[ArchivedFile, _Mapping]] = ..., chunk: _Optional[_Union[FileChunk, _Mapping]] = ..., series: _Optional[_Union[SeriesMarker, _Mapping]] = ...) -> None: ...
