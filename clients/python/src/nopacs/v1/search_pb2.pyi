from nopacs.v1 import catalog_pb2 as _catalog_pb2
from nopacs.v1 import job_pb2 as _job_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class SearchLevel(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    SEARCH_LEVEL_UNSPECIFIED: _ClassVar[SearchLevel]
    SEARCH_LEVEL_SERIES: _ClassVar[SearchLevel]
    SEARCH_LEVEL_STUDY: _ClassVar[SearchLevel]
    SEARCH_LEVEL_PATIENT: _ClassVar[SearchLevel]
SEARCH_LEVEL_UNSPECIFIED: SearchLevel
SEARCH_LEVEL_SERIES: SearchLevel
SEARCH_LEVEL_STUDY: SearchLevel
SEARCH_LEVEL_PATIENT: SearchLevel

class BackfillAttributeRequest(_message.Message):
    __slots__ = ("tenant", "attribute")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ATTRIBUTE_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    attribute: str
    def __init__(self, tenant: _Optional[str] = ..., attribute: _Optional[str] = ...) -> None: ...

class BackfillAttributeResponse(_message.Message):
    __slots__ = ("job",)
    JOB_FIELD_NUMBER: _ClassVar[int]
    job: _job_pb2.Job
    def __init__(self, job: _Optional[_Union[_job_pb2.Job, _Mapping]] = ...) -> None: ...

class SearchRequest(_message.Message):
    __slots__ = ("tenant", "level", "query", "page_size", "page_token", "count", "facet", "order")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    LEVEL_FIELD_NUMBER: _ClassVar[int]
    QUERY_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    COUNT_FIELD_NUMBER: _ClassVar[int]
    FACET_FIELD_NUMBER: _ClassVar[int]
    ORDER_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    level: SearchLevel
    query: str
    page_size: int
    page_token: str
    count: bool
    facet: str
    order: _containers.RepeatedCompositeFieldContainer[SearchOrder]
    def __init__(self, tenant: _Optional[str] = ..., level: _Optional[_Union[SearchLevel, str]] = ..., query: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., count: _Optional[bool] = ..., facet: _Optional[str] = ..., order: _Optional[_Iterable[_Union[SearchOrder, _Mapping]]] = ...) -> None: ...

class SearchOrder(_message.Message):
    __slots__ = ("field", "descending")
    FIELD_FIELD_NUMBER: _ClassVar[int]
    DESCENDING_FIELD_NUMBER: _ClassVar[int]
    field: str
    descending: bool
    def __init__(self, field: _Optional[str] = ..., descending: _Optional[bool] = ...) -> None: ...

class SearchResponse(_message.Message):
    __slots__ = ("patients", "studies", "series", "next_page_token", "total_count", "total_is_lower_bound", "facet")
    PATIENTS_FIELD_NUMBER: _ClassVar[int]
    STUDIES_FIELD_NUMBER: _ClassVar[int]
    SERIES_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TOTAL_COUNT_FIELD_NUMBER: _ClassVar[int]
    TOTAL_IS_LOWER_BOUND_FIELD_NUMBER: _ClassVar[int]
    FACET_FIELD_NUMBER: _ClassVar[int]
    patients: _containers.RepeatedCompositeFieldContainer[_catalog_pb2.Patient]
    studies: _containers.RepeatedCompositeFieldContainer[_catalog_pb2.Study]
    series: _containers.RepeatedCompositeFieldContainer[_catalog_pb2.Series]
    next_page_token: str
    total_count: int
    total_is_lower_bound: bool
    facet: _containers.RepeatedCompositeFieldContainer[FacetValue]
    def __init__(self, patients: _Optional[_Iterable[_Union[_catalog_pb2.Patient, _Mapping]]] = ..., studies: _Optional[_Iterable[_Union[_catalog_pb2.Study, _Mapping]]] = ..., series: _Optional[_Iterable[_Union[_catalog_pb2.Series, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., total_count: _Optional[int] = ..., total_is_lower_bound: _Optional[bool] = ..., facet: _Optional[_Iterable[_Union[FacetValue, _Mapping]]] = ...) -> None: ...

class FacetValue(_message.Message):
    __slots__ = ("value", "count")
    VALUE_FIELD_NUMBER: _ClassVar[int]
    COUNT_FIELD_NUMBER: _ClassVar[int]
    value: str
    count: int
    def __init__(self, value: _Optional[str] = ..., count: _Optional[int] = ...) -> None: ...

class ListSearchAttributesRequest(_message.Message):
    __slots__ = ("tenant",)
    TENANT_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    def __init__(self, tenant: _Optional[str] = ...) -> None: ...

class ListSearchAttributesResponse(_message.Message):
    __slots__ = ("attributes", "catalog_fields")
    ATTRIBUTES_FIELD_NUMBER: _ClassVar[int]
    CATALOG_FIELDS_FIELD_NUMBER: _ClassVar[int]
    attributes: _containers.RepeatedCompositeFieldContainer[SearchAttribute]
    catalog_fields: _containers.RepeatedCompositeFieldContainer[SearchCatalogField]
    def __init__(self, attributes: _Optional[_Iterable[_Union[SearchAttribute, _Mapping]]] = ..., catalog_fields: _Optional[_Iterable[_Union[SearchCatalogField, _Mapping]]] = ...) -> None: ...

class SearchAttribute(_message.Message):
    __slots__ = ("field", "ready", "series_skipped", "description", "kind", "example", "multi", "sortable", "aliases", "alias_level")
    FIELD_FIELD_NUMBER: _ClassVar[int]
    READY_FIELD_NUMBER: _ClassVar[int]
    SERIES_SKIPPED_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    EXAMPLE_FIELD_NUMBER: _ClassVar[int]
    MULTI_FIELD_NUMBER: _ClassVar[int]
    SORTABLE_FIELD_NUMBER: _ClassVar[int]
    ALIASES_FIELD_NUMBER: _ClassVar[int]
    ALIAS_LEVEL_FIELD_NUMBER: _ClassVar[int]
    field: str
    ready: bool
    series_skipped: int
    description: str
    kind: str
    example: str
    multi: bool
    sortable: bool
    aliases: _containers.RepeatedScalarFieldContainer[str]
    alias_level: str
    def __init__(self, field: _Optional[str] = ..., ready: _Optional[bool] = ..., series_skipped: _Optional[int] = ..., description: _Optional[str] = ..., kind: _Optional[str] = ..., example: _Optional[str] = ..., multi: _Optional[bool] = ..., sortable: _Optional[bool] = ..., aliases: _Optional[_Iterable[str]] = ..., alias_level: _Optional[str] = ...) -> None: ...

class SearchCatalogField(_message.Message):
    __slots__ = ("field", "level", "description", "kind", "example", "sortable", "aliases")
    FIELD_FIELD_NUMBER: _ClassVar[int]
    LEVEL_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    EXAMPLE_FIELD_NUMBER: _ClassVar[int]
    SORTABLE_FIELD_NUMBER: _ClassVar[int]
    ALIASES_FIELD_NUMBER: _ClassVar[int]
    field: str
    level: str
    description: str
    kind: str
    example: str
    sortable: bool
    aliases: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, field: _Optional[str] = ..., level: _Optional[str] = ..., description: _Optional[str] = ..., kind: _Optional[str] = ..., example: _Optional[str] = ..., sortable: _Optional[bool] = ..., aliases: _Optional[_Iterable[str]] = ...) -> None: ...
